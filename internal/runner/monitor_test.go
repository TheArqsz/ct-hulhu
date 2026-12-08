package runner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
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

	writer, err := output.NewWriter(fullDevice, false, "domains", false)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(&Options{Timeout: 5, BatchSize: 10, Workers: 4, Output: fullDevice})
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
