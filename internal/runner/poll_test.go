package runner

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
	"github.com/TheArqsz/ct-hulhu/internal/output"
)

type pollSource struct {
	mu       sync.Mutex
	treeSize int64
	treeErr  error
	cancel   func()
	fail     func(start, end int64) error
	requests [][2]int64
}

func (s *pollSource) TreeSize(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.treeSize, s.treeErr
}

func (s *pollSource) Entries(_ context.Context, start, end int64) ([]ctlog.RawEntry, error) {
	s.mu.Lock()
	s.requests = append(s.requests, [2]int64{start, end})
	s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.fail != nil {
		if err := s.fail(start, end); err != nil {
			return nil, err
		}
	}
	return make([]ctlog.RawEntry, end-start+1), nil
}

func (s *pollSource) requested() [][2]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func pollRunner(t *testing.T) (*Runner, *output.Writer) {
	t.Helper()
	configureLogger(true, false, true)
	outPath := filepath.Join(t.TempDir(), "out.txt")
	writer, err := output.NewWriter(outPath, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	return &Runner{opts: &Options{BatchSize: 10, Workers: 1, StateDir: t.TempDir()}}, writer
}

func poll(t *testing.T, ctx context.Context, src *pollSource, prevSize int64, gaps []ctlog.Range) (int64, []ctlog.Range) {
	t.Helper()
	r, writer := pollRunner(t)
	p, _ := r.pollLog(ctx, src, logTarget{url: "https://log.example/"},
		monitorPos{pos: prevSize, gaps: gaps}, true, certparser.New(nil), writer)
	return p.pos, p.gaps
}

func TestPollLog_FailedDeltaRecordedAndPositionAdvances(t *testing.T) {
	src := &pollSource{treeSize: 30, fail: func(start, end int64) error {
		if start == 10 {
			return errors.New("boom")
		}
		return nil
	}}

	pos, gaps := poll(t, context.Background(), src, 10, nil)

	if pos != 30 {
		t.Errorf("position = %d, want 30", pos)
	}
	if want := []ctlog.Range{{Start: 10, End: 20}}; !slices.Equal(gaps, want) {
		t.Errorf("gaps = %v, want %v", gaps, want)
	}
}

func TestPollLog_RetriesGapWhenTreeUnchanged(t *testing.T) {
	src := &pollSource{treeSize: 30}
	gaps := []ctlog.Range{{Start: 10, End: 20}}

	pos, remaining := poll(t, context.Background(), src, 30, gaps)

	if pos != 30 {
		t.Errorf("position = %d, want 30", pos)
	}
	if len(remaining) != 0 {
		t.Errorf("gaps = %v, want none", remaining)
	}
	if want := [][2]int64{{10, 19}}; !slices.Equal(src.requested(), want) {
		t.Errorf("requests = %v, want %v", src.requested(), want)
	}
}

func TestPollLog_PermanentFailureStaysRecorded(t *testing.T) {
	src := &pollSource{treeSize: 30, fail: func(start, end int64) error {
		if start == 10 {
			return &ctlog.StatusError{StatusCode: http.StatusForbidden, URL: "test"}
		}
		return nil
	}}
	gaps := []ctlog.Range{{Start: 10, End: 20}}

	_, remaining := poll(t, context.Background(), src, 30, gaps)

	if want := []ctlog.Range{{Start: 10, End: 20}}; !slices.Equal(remaining, want) {
		t.Errorf("gaps = %v, want %v", remaining, want)
	}
	if want := [][2]int64{{10, 19}}; !slices.Equal(src.requested(), want) {
		t.Errorf("requests = %v, want %v (4xx must not be retried)", src.requested(), want)
	}
}

func TestPollLog_MergesAdjacentGaps(t *testing.T) {
	gaps := []ctlog.Range{{Start: 7, End: 12}, {Start: 3, End: 7}}

	t.Run("requests merged", func(t *testing.T) {
		src := &pollSource{treeSize: 12}
		_, remaining := poll(t, context.Background(), src, 12, gaps)

		if len(remaining) != 0 {
			t.Errorf("gaps = %v, want none", remaining)
		}
		if want := [][2]int64{{3, 9}, {10, 11}}; !slices.Equal(src.requested(), want) {
			t.Errorf("requests = %v, want %v", src.requested(), want)
		}
	})

	t.Run("failed gaps returned as one range", func(t *testing.T) {
		src := &pollSource{treeSize: 12, fail: func(start, end int64) error {
			return errors.New("boom")
		}}
		_, remaining := poll(t, context.Background(), src, 12, gaps)

		if want := []ctlog.Range{{Start: 3, End: 12}}; !slices.Equal(remaining, want) {
			t.Errorf("gaps = %v, want %v", remaining, want)
		}
	})
}

func TestPollLog_TreeSizeErrorKeepsState(t *testing.T) {
	src := &pollSource{treeErr: errors.New("boom")}
	gaps := []ctlog.Range{{Start: 10, End: 20}}

	pos, remaining := poll(t, context.Background(), src, 30, gaps)

	if pos != 30 {
		t.Errorf("position = %d, want 30", pos)
	}
	if !slices.Equal(remaining, gaps) {
		t.Errorf("gaps = %v, want %v", remaining, gaps)
	}
	if n := len(src.requested()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

func TestPollLog_CancelReturnsStateUnchanged(t *testing.T) {
	t.Run("cancel during new delta", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		src := &pollSource{treeSize: 30, cancel: cancel}

		pos, remaining := poll(t, ctx, src, 10, nil)

		if pos != 10 || len(remaining) != 0 {
			t.Errorf("poll = (%d, %v), want (10, [])", pos, remaining)
		}
	})

	t.Run("cancel while retrying a previous gap", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		src := &pollSource{treeSize: 30, cancel: cancel, fail: func(start, end int64) error {
			return errors.New("boom")
		}}
		gaps := []ctlog.Range{{Start: 0, End: 5}}

		pos, remaining := poll(t, ctx, src, 10, gaps)

		if pos != 10 || !slices.Equal(remaining, gaps) {
			t.Errorf("poll = (%d, %v), want (10, %v)", pos, remaining, gaps)
		}
	})
}

func TestPollLog_StepBoundsNewEntries(t *testing.T) {
	r, writer := pollRunner(t)
	r.step = 20
	src := &pollSource{treeSize: 50}

	p, again := r.pollLog(context.Background(), src, logTarget{url: "https://log.example/"},
		monitorPos{}, true, certparser.New(nil), writer)

	if p.pos != 20 || !again {
		t.Errorf("poll = (%d, %v), want (20, true)", p.pos, again)
	}
}

func TestPollLog_NoImmediateRepollWithoutProgress(t *testing.T) {
	r, writer := pollRunner(t)
	r.step = 20
	src := &pollSource{treeSize: 50, fail: func(int64, int64) error {
		return &ctlog.StatusError{StatusCode: http.StatusForbidden, URL: "test"}
	}}

	_, again := r.pollLog(context.Background(), src, logTarget{url: "https://log.example/"},
		monitorPos{}, true, certparser.New(nil), writer)

	if again {
		t.Error("again = true after a poll that fetched nothing")
	}
}

func TestPollLog_SmallerTreeKeepsPosition(t *testing.T) {
	pos, gaps := poll(t, context.Background(), &pollSource{treeSize: 5}, 30, nil)
	if pos != 30 || len(gaps) != 0 {
		t.Errorf("poll = (%d, %v), want (30, [])", pos, gaps)
	}
}

func TestFollowLog_DrainsBacklogWithoutWaitingOrRetryingGaps(t *testing.T) {
	r, writer := pollRunner(t)
	r.step = 20
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := &pollSource{treeSize: 50, fail: func(start, _ int64) error {
		switch start {
		case 0:
			return &ctlog.StatusError{StatusCode: http.StatusForbidden, URL: "test"}
		case 40:
			close(done)
		}
		return nil
	}}
	result := make(chan error, 1)
	go func() {
		result <- r.monitorLogs(ctx, []monitorLog{{source: src, target: logTarget{url: "https://log.example/"}}},
			certparser.New(nil), writer, time.Hour)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("backlog was not drained before the next interval")
	}
	cancel()
	if err := awaitMonitor(t, result); err != nil {
		t.Errorf("monitorLogs() = %v, want nil", err)
	}
	want := [][2]int64{{0, 9}, {10, 19}, {20, 29}, {30, 39}, {40, 49}}
	if !slices.Equal(src.requested(), want) {
		t.Errorf("requests = %v, want %v", src.requested(), want)
	}
}

func TestTakeRetry(t *testing.T) {
	gaps := []ctlog.Range{{Start: 0, End: 30}, {Start: 50, End: 60}}
	retry, keep, next := takeRetry(gaps, 0, 20)
	if !slices.Equal(retry, []ctlog.Range{{Start: 0, End: 20}}) ||
		!slices.Equal(keep, []ctlog.Range{{Start: 20, End: 30}, {Start: 50, End: 60}}) || next != 20 {
		t.Errorf("first = (%v, %v, %d)", retry, keep, next)
	}
	retry, keep, next = takeRetry(gaps, next, 20)
	if !slices.Equal(retry, []ctlog.Range{{Start: 20, End: 30}, {Start: 50, End: 60}}) ||
		!slices.Equal(keep, []ctlog.Range{{Start: 0, End: 20}}) || next != 60 {
		t.Errorf("second = (%v, %v, %d)", retry, keep, next)
	}
	retry, _, _ = takeRetry(gaps, next, 20)
	if !slices.Equal(retry, []ctlog.Range{{Start: 0, End: 20}}) {
		t.Errorf("wrapped = %v", retry)
	}
}

func TestPollLog_WarnOnceStateClearsOnRecovery(t *testing.T) {
	r, writer := pollRunner(t)
	src := &pollSource{treeErr: errors.New("boom")}
	next := func(p monitorPos) monitorPos {
		p, _ = r.pollLog(context.Background(), src, logTarget{url: "https://log.example/"},
			p, true, certparser.New(nil), writer)
		return p
	}

	p := next(monitorPos{pos: 30})
	if !p.unreachable {
		t.Error("unreachable not set after a failed poll")
	}
	src.treeErr, src.treeSize = nil, 5
	p = next(p)
	if p.unreachable || !p.shrunk {
		t.Errorf("unreachable = %v, shrunk = %v, want false, true", p.unreachable, p.shrunk)
	}
	src.treeSize = 30
	if p = next(p); p.shrunk {
		t.Error("shrunk not cleared after the tree caught up")
	}
}

func TestPollLog_UnfetchedWarningShowsFullURL(t *testing.T) {
	const logURL = "https://ct.example.com/logs/nimbus2026/with/a/long/path/"
	r, writer := pollRunner(t)
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	setStderr(t, stderr)
	configureLogger(false, false, true)
	t.Cleanup(func() { configureLogger(true, false, true) })
	src := &pollSource{treeSize: 5, fail: func(int64, int64) error {
		return &ctlog.StatusError{StatusCode: http.StatusForbidden, URL: "test"}
	}}

	r.pollLog(context.Background(), src, logTarget{url: logURL}, monitorPos{}, true, certparser.New(nil), writer)

	out, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	want := "[" + logURL + "] 5 entries not fetched, will retry"
	if !strings.Contains(string(out), want) {
		t.Errorf("log output = %q, want it to contain %q", out, want)
	}
}

func TestPollLog_StepsDoNotShareBatches(t *testing.T) {
	r, writer := pollRunner(t)
	r.step = 25
	src := &pollSource{treeSize: 100}
	target := logTarget{url: "https://log.example/"}

	p := monitorPos{pos: 7}
	var batches [][]int64
	for range 3 {
		before := len(src.requested())
		p, _ = r.pollLog(context.Background(), src, target, p, true, certparser.New(nil), writer)
		var seen []int64
		for _, rq := range src.requested()[before:] {
			if b := rq[0] / 10; !slices.Contains(seen, b) {
				seen = append(seen, b)
			}
		}
		batches = append(batches, seen)
	}

	for i := 1; i < len(batches); i++ {
		for _, b := range batches[i] {
			if slices.Contains(batches[i-1], b) {
				t.Errorf("poll %d refetched batch %d from poll %d: %v", i, b, i-1, batches)
			}
		}
	}
}

func TestStepEnd(t *testing.T) {
	tests := []struct {
		name                     string
		pos, newSize, step, size int64
		want                     int64
	}{
		{"aligned start", 0, 100, 25, 10, 20},
		{"unaligned start", 7, 100, 25, 10, 30},
		{"step smaller than batch keeps progress", 0, 100, 5, 10, 5},
		{"step ends exactly on boundary", 10, 100, 20, 10, 30},
		{"end at tree size is not rounded", 90, 95, 25, 10, 95},
		{"step reaching tree size is not rounded", 70, 95, 25, 10, 95},
		{"batch of one", 7, 100, 25, 1, 32},
		{"zero batch", 7, 100, 25, 0, 32},
		{"negative batch", 7, 100, 25, -4, 32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stepEnd(tt.pos, tt.newSize, tt.step, tt.size); got != tt.want {
				t.Errorf("stepEnd(%d, %d, %d, %d) = %d, want %d",
					tt.pos, tt.newSize, tt.step, tt.size, got, tt.want)
			}
		})
	}
}
