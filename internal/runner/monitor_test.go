package runner

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
	"github.com/TheArqsz/ct-hulhu/internal/loglist"
	"github.com/TheArqsz/ct-hulhu/internal/output"
)

type trackedSource struct {
	polls atomic.Int64
	tree  func(ctx context.Context, poll int64) (int64, error)
}

func (s *trackedSource) TreeSize(ctx context.Context) (int64, error) {
	return s.tree(ctx, s.polls.Add(1))
}

func (s *trackedSource) Entries(context.Context, int64, int64) ([]ctlog.RawEntry, error) {
	return nil, errors.New("unexpected entries request")
}

func hangUntilDone(ctx context.Context, _ int64) (int64, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func awaitMonitor(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("monitorLogs did not return")
		return nil
	}
}

func TestMonitorLogs_HangingLogDoesNotStopOthers(t *testing.T) {
	r, writer := pollRunner(t)
	fastPolled := make(chan struct{})
	logs := []monitorLog{
		{source: &trackedSource{tree: hangUntilDone}, target: logTarget{url: "https://slow.example/"}, treeSize: 10},
		{source: &trackedSource{tree: func(_ context.Context, n int64) (int64, error) {
			if n == 3 {
				close(fastPolled)
			}
			return 10, nil
		}}, target: logTarget{url: "https://fast.example/"}, treeSize: 10},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.monitorLogs(ctx, logs, certparser.New(nil), writer, time.Millisecond) }()

	select {
	case <-fastPolled:
	case <-time.After(10 * time.Second):
		t.Fatal("fast log was not polled again while the slow log was hanging")
	}
	cancel()
	if err := awaitMonitor(t, done); err != nil {
		t.Errorf("monitorLogs() = %v, want nil", err)
	}
}

func TestMonitorLogs_CancelStopsCleanly(t *testing.T) {
	r, writer := pollRunner(t)
	started := make(chan struct{})
	logs := []monitorLog{
		{source: &trackedSource{tree: func(ctx context.Context, n int64) (int64, error) {
			if n == 1 {
				close(started)
			}
			return hangUntilDone(ctx, n)
		}}, target: logTarget{url: "https://hang.example/"}, treeSize: 10},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.monitorLogs(ctx, logs, certparser.New(nil), writer, time.Millisecond) }()

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("poll never started")
	}
	cancel()
	if err := awaitMonitor(t, done); err != nil {
		t.Errorf("monitorLogs() = %v, want nil", err)
	}
}

func TestMonitorLogs_WriteErrorStopsAllLogs(t *testing.T) {
	requireDevFull(t)
	configureLogger(true, false, true)
	srv := newFakeLog(t, 40, certLeafB64(t), okStatus)

	writer, err := output.NewWriter(fullDevice, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(&Options{Timeout: 5, BatchSize: 10, Workers: 4, Output: fullDevice, StateDir: t.TempDir()})
	target := logTarget{url: srv.srv.URL}
	logs := []monitorLog{
		{source: r.newSource(target), target: target},
		{source: &trackedSource{tree: hangUntilDone}, target: logTarget{url: "https://hang.example/"}},
	}

	ctx := t.Context()
	done := make(chan error, 1)
	go func() { done <- r.monitorLogs(ctx, logs, certparser.New(nil), writer, time.Hour) }()

	err = awaitMonitor(t, done)
	if !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "writing output") {
		t.Errorf("monitorLogs() = %v, want a writing output error wrapping ENOSPC", err)
	}
}

func monitorFixture(t *testing.T, resume bool, treeSize int64) (*Runner, logTarget, *fakeCTLog) {
	t.Helper()
	configureLogger(true, false, true)
	srv := newFakeCTLog(t, treeSize, okStatus)
	r := New(&Options{Timeout: 5, BatchSize: 10, Workers: 1, Resume: resume,
		StateDir: filepath.Join(t.TempDir(), "state")})
	return r, logTarget{url: srv.srv.URL}, srv
}

func TestInitMonitorLogs_StartPosition(t *testing.T) {
	for name, tc := range map[string]struct {
		resume bool
		saved  bool
		want   int64
	}{
		"resume without state":  {resume: true, want: 40},
		"resume with state":     {resume: true, saved: true, want: 15},
		"no resume, with state": {saved: true, want: 40},
	} {
		t.Run(name, func(t *testing.T) {
			r, target, _ := monitorFixture(t, tc.resume, 40)
			if tc.saved {
				if err := r.saveMonitorState(monitorState{LogURL: target.url, Position: 15}); err != nil {
					t.Fatal(err)
				}
			}
			logs, err := r.initMonitorLogs(t.Context(), []logTarget{target})
			if err != nil || len(logs) != 1 || logs[0].treeSize != tc.want {
				t.Fatalf("init = (%+v, %v), want position %d", logs, err, tc.want)
			}
			got, err := r.loadMonitorState(target.url)
			if err != nil || got == nil || got.Position != tc.want {
				t.Errorf("saved state = (%+v, %v), want position %d", got, err, tc.want)
			}
		})
	}
}

func TestInitMonitorLogs_DamagedState(t *testing.T) {
	for _, resume := range []bool{true, false} {
		r, target, _ := monitorFixture(t, resume, 40)
		if err := os.MkdirAll(r.opts.StateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.monitorStatePath(target.url), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := r.initMonitorLogs(t.Context(), []logTarget{target})
		if (err != nil) != resume {
			t.Errorf("resume=%v: err = %v", resume, err)
		}
	}
}

func TestInitMonitorLogs_UnreachableLogWithStateIsKept(t *testing.T) {
	r, target, srv := monitorFixture(t, true, 40)
	srv.srv.Close()
	if err := r.saveMonitorState(monitorState{LogURL: target.url, Position: 15}); err != nil {
		t.Fatal(err)
	}
	logs, err := r.initMonitorLogs(t.Context(), []logTarget{target})
	if err != nil || len(logs) != 1 || logs[0].treeSize != 15 {
		t.Fatalf("init = (%+v, %v), want the log at 15", logs, err)
	}
}

func TestInitMonitorLogs_ResumesGaps(t *testing.T) {
	r, target, _ := monitorFixture(t, true, 40)
	gaps := []ctlog.Range{{Start: 3, End: 7}}
	if err := r.saveMonitorState(monitorState{LogURL: target.url, Position: 15, Gaps: gaps}); err != nil {
		t.Fatal(err)
	}
	logs, err := r.initMonitorLogs(t.Context(), []logTarget{target})
	if err != nil || len(logs) != 1 || !slices.Equal(logs[0].gaps, gaps) {
		t.Fatalf("init = (%+v, %v), want gaps %v", logs, err, gaps)
	}
}

func TestInitMonitorLogs_DeduplicatesTrailingSlash(t *testing.T) {
	r, target, _ := monitorFixture(t, false, 40)
	logs, err := r.initMonitorLogs(t.Context(), []logTarget{target, {url: target.url + "/"}})
	if err != nil || len(logs) != 1 {
		t.Fatalf("init = (%+v, %v), want one log", logs, err)
	}
}

func TestInitMonitorLogs_SavesTiled(t *testing.T) {
	r, _ := pollRunner(t)
	r.opts.Timeout = 5
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("log.example.com/2027h1\n5\nhash\n\n"))
	}))
	defer srv.Close()

	if _, err := r.initMonitorLogs(t.Context(), []logTarget{{url: srv.URL, tiled: true}}); err != nil {
		t.Fatal(err)
	}
	got, err := r.loadMonitorState(srv.URL)
	if err != nil || got == nil || !got.Tiled {
		t.Errorf("saved state = (%+v, %v), want tiled", got, err)
	}
}

func TestMonitorLogs_CancelKeepsLastCompletedStep(t *testing.T) {
	r, writer := pollRunner(t)
	r.step = 10
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := &pollSource{treeSize: 40}
	src.fail = func(start, _ int64) error {
		if start == 20 {
			cancel()
			return context.Canceled
		}
		return nil
	}
	target := logTarget{url: "https://log.example/", tiled: true}

	err := r.monitorLogs(ctx, []monitorLog{{source: src, target: target}},
		certparser.New(nil), writer, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.loadMonitorState(target.url)
	if err != nil || got == nil || got.Position != 20 || !got.Tiled {
		t.Errorf("saved state = (%+v, %v), want tiled at 20", got, err)
	}
}

func TestMonitorLogs_SaveFailure(t *testing.T) {
	for _, resume := range []bool{true, false} {
		r, writer := pollRunner(t)
		notADir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(notADir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r.opts.StateDir, r.opts.Resume = notADir, resume
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		err := r.monitorLogs(ctx, []monitorLog{{source: &pollSource{treeSize: 10},
			target: logTarget{url: "https://log.example/"}}}, certparser.New(nil), writer, time.Millisecond)

		if (err != nil) != resume {
			t.Errorf("resume=%v: err = %v", resume, err)
		}
	}
}

func TestAddSavedLogs(t *testing.T) {
	r := New(&Options{StateDir: t.TempDir()})
	entry := func(url string) loglist.LogWithOperator {
		return loglist.LogWithOperator{Log: loglist.Log{URL: url}}
	}
	usable, readonly, unseen := entry("https://a.example/"), entry("https://b.example/"), entry("https://c.example/")
	for _, u := range []string{usable.Log.URL, readonly.Log.URL} {
		if err := r.saveMonitorState(monitorState{LogURL: u}); err != nil {
			t.Fatal(err)
		}
	}

	got := r.addSavedLogs([]loglist.LogWithOperator{usable}, []loglist.LogWithOperator{usable, readonly, unseen})

	var urls []string
	for _, l := range got {
		urls = append(urls, l.Log.URL)
	}
	if want := []string{usable.Log.URL, readonly.Log.URL}; !slices.Equal(urls, want) {
		t.Errorf("urls = %v, want %v", urls, want)
	}
}

func TestResolveLogTargets_ResumeKeepsUnreachableNamedLog(t *testing.T) {
	r, _, _ := monitorFixture(t, true, 40)
	const url = "https://down.invalid/"
	r.opts.Monitor, r.opts.LogURL = true, stringSlice{url}
	if err := r.saveMonitorState(monitorState{LogURL: url, Tiled: true, Position: 3}); err != nil {
		t.Fatal(err)
	}

	got, err := r.resolveLogTargets(t.Context())

	if want := []logTarget{{url: url, tiled: true}}; err != nil || !slices.Equal(got, want) {
		t.Errorf("targets = (%v, %v), want %v", got, err, want)
	}
}

func TestResolveLogTargets_DamagedStateOfUnreachableLog(t *testing.T) {
	r, _, _ := monitorFixture(t, true, 40)
	const url = "https://down.invalid/"
	r.opts.Monitor, r.opts.LogURL = true, stringSlice{url}
	if err := os.MkdirAll(r.opts.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.monitorStatePath(url), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	targets, err := r.resolveLogTargets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.initMonitorLogs(t.Context(), targets)

	if err == nil || !strings.Contains(err.Error(), r.monitorStatePath(url)) {
		t.Errorf("err = %v, want one naming the state file", err)
	}
}
