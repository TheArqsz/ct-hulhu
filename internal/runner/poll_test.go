package runner

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"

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
	writer, err := output.NewWriter(outPath, false, "domains", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	return &Runner{opts: &Options{BatchSize: 10, Workers: 1}}, writer
}

func poll(t *testing.T, ctx context.Context, src *pollSource, prevSize int64, gaps []ctlog.Range) (int64, []ctlog.Range) {
	t.Helper()
	r, writer := pollRunner(t)
	return r.pollLog(ctx, src, logTarget{url: "https://log.example/"}, prevSize, gaps,
		certparser.New(nil), writer)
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
