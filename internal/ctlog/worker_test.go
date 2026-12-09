package ctlog

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewWorkerPool(t *testing.T) {
	source := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(source, 256, 4)

	if pool.source != source {
		t.Error("source not set")
	}
	if pool.batchSize != 256 {
		t.Errorf("batchSize = %d, want 256", pool.batchSize)
	}
	if pool.maxWorkers != 4 {
		t.Errorf("maxWorkers = %d, want 4", pool.maxWorkers)
	}
}

func TestDroppedEntries_Initial(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 4)

	if pool.DroppedEntries() != 0 {
		t.Errorf("DroppedEntries() = %d, want 0", pool.DroppedEntries())
	}
}

func TestErrorInfo_NoRequests(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 4)

	got := pool.ErrorInfo()
	if got != "no requests made" {
		t.Errorf("ErrorInfo() = %q, want 'no requests made'", got)
	}
}

type fakeSource struct {
	mu       sync.Mutex
	requests [][2]int64
}

func (f *fakeSource) TreeSize(context.Context) (int64, error) {
	return 0, nil
}

func (f *fakeSource) Entries(_ context.Context, start, end int64) ([]RawEntry, error) {
	f.mu.Lock()
	f.requests = append(f.requests, [2]int64{start, end})
	f.mu.Unlock()

	entries := make([]RawEntry, end-start+1)
	return entries, nil
}

func TestFetchRange_FromSource(t *testing.T) {
	source := &fakeSource{}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 5, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}

	var total int
	for b := range results {
		total += len(b.Entries)
	}
	if total != 5 {
		t.Errorf("delivered %d entries, want 5", total)
	}
}

func TestFetchRange_AlignedBatches(t *testing.T) {
	source := &fakeSource{}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 5, 27, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}

	want := [][2]int64{{5, 9}, {10, 19}, {20, 26}}
	if !slices.Equal(source.requests, want) {
		t.Errorf("requests = %v, want %v", source.requests, want)
	}

	seen := make(map[int64]int)
	for b := range results {
		for i := range b.Entries {
			seen[b.StartIndex+int64(i)]++
		}
	}
	for idx := int64(5); idx < 27; idx++ {
		if seen[idx] != 1 {
			t.Errorf("index %d delivered %d times, want 1", idx, seen[idx])
		}
	}
	if len(seen) != 22 {
		t.Errorf("delivered %d distinct indices, want 22", len(seen))
	}
}

func TestFetchRange_EmptyRange(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 1)

	results := make(chan EntryBatch, 1)
	err := pool.FetchRange(context.Background(), 10, 10, results)
	if err != nil {
		t.Fatalf("expected nil error for empty range, got: %v", err)
	}

	_, ok := <-results
	if ok {
		t.Error("expected closed channel for empty range")
	}
}

func TestFetchRange_Basic(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Write([]byte(`{"entries":[{"leaf_input":"dGVzdA==","extra_data":""}]}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	pool := NewWorkerPool(client, 10, 1)

	results := make(chan EntryBatch, 10)
	err := pool.FetchRange(context.Background(), 0, 5, results)
	if err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}

	var batches []EntryBatch
	for b := range results {
		batches = append(batches, b)
	}
	if len(batches) == 0 {
		t.Fatal("expected at least one batch")
	}
}

func TestFetchRange_ContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Write([]byte(`{"entries":[]}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	pool := NewWorkerPool(client, 10, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	results := make(chan EntryBatch, 10)
	err := pool.FetchRange(ctx, 0, 1000, results)
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
}

func TestFetchRange_CancelInFlightNotDropped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 10*time.Second, 0)
	pool := NewWorkerPool(client, 10, 1)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	results := make(chan EntryBatch, 10)
	_ = pool.FetchRange(ctx, 0, 10, results)

	if dropped := pool.DroppedEntries(); dropped != 0 {
		t.Errorf("DroppedEntries() = %d after cancellation, want 0", dropped)
	}
}

func TestFetchRange_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	pool := NewWorkerPool(client, 10, 1)

	results := make(chan EntryBatch, 10)
	err := pool.FetchRange(context.Background(), 0, 5, results)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if pool.DroppedEntries() == 0 {
		t.Error("expected dropped entries after server errors")
	}
}

func TestSetDebugLog(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 4)

	var called bool
	pool.SetDebugLog(func(format string, args ...any) {
		called = true
	})
	pool.debug("test %d", 1)
	if !called {
		t.Error("debug log function was not called")
	}
}

func TestDebug_NilHandler(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 4)
	pool.debug("test %d", 1)
}

func TestErrorInfo_WithStats(t *testing.T) {
	client := NewClient("https://example.com", 5*time.Second, 0)
	pool := NewWorkerPool(client, 256, 4)
	pool.errCount.Add(2)
	pool.successCount.Add(8)

	got := pool.ErrorInfo()
	want := fmt.Sprintf("2 errors / 10 total requests (20.0%% error rate)")
	if got != want {
		t.Errorf("ErrorInfo() = %q, want %q", got, want)
	}
}

func TestFetchRange_RateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"entries":[{"leaf_input":"dGVzdA==","extra_data":""}]}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	client.SetRateLimit(100)
	pool := NewWorkerPool(client, 10, 1)

	results := make(chan EntryBatch, 10)
	err := pool.FetchRange(context.Background(), 0, 5, results)
	if err != nil {
		t.Fatalf("FetchRange with rate limit error: %v", err)
	}

	for range results {
	}
}

type scriptedSource struct {
	mu       sync.Mutex
	requests [][2]int64
	respond  func(start, end int64, attempt int) ([]RawEntry, error)
}

func (s *scriptedSource) TreeSize(context.Context) (int64, error) {
	return 0, nil
}

func (s *scriptedSource) Entries(_ context.Context, start, end int64) ([]RawEntry, error) {
	s.mu.Lock()
	attempt := 0
	for _, r := range s.requests {
		if r[0] == start {
			attempt++
		}
	}
	s.requests = append(s.requests, [2]int64{start, end})
	s.mu.Unlock()
	return s.respond(start, end, attempt)
}

func (s *scriptedSource) requestsFrom(start int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.requests {
		if r[0] == start {
			n++
		}
	}
	return n
}

func span(start, end int64) []RawEntry {
	return make([]RawEntry, end-start+1)
}

func drainIndices(results <-chan EntryBatch) map[int64]int {
	seen := make(map[int64]int)
	for b := range results {
		for i := range b.Entries {
			seen[b.StartIndex+int64(i)]++
		}
	}
	return seen
}

func TestFetchRange_RecoversFromTransientFailure(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 10 && attempt == 0 {
			return nil, errors.New("boom")
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 30, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	seen := drainIndices(results)

	if len(seen) != 30 {
		t.Errorf("delivered %d distinct indices, want 30", len(seen))
	}
	if ranges := pool.DroppedRanges(); len(ranges) != 0 {
		t.Errorf("DroppedRanges() = %v, want none", ranges)
	}
}

func TestFetchRange_MidBatchFailureResumesFromRemainder(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		switch {
		case start == 0:
			return span(0, 3), nil
		case start == 4 && attempt == 0:
			return nil, errors.New("boom")
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 10, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	seen := drainIndices(results)

	want := [][2]int64{{0, 9}, {4, 9}, {4, 9}}
	if !slices.Equal(source.requests, want) {
		t.Errorf("requests = %v, want %v", source.requests, want)
	}
	for idx := range int64(10) {
		if seen[idx] != 1 {
			t.Errorf("index %d delivered %d times, want 1", idx, seen[idx])
		}
	}
	if ranges := pool.DroppedRanges(); len(ranges) != 0 {
		t.Errorf("DroppedRanges() = %v, want none", ranges)
	}
}

func TestFetchRange_EmptyResponseRetriedThenRecorded(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 10 {
			return nil, nil
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 30, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	seen := drainIndices(results)

	if n := source.requestsFrom(10); n != maxItemRetries+1 {
		t.Errorf("requests from 10 = %d, want %d", n, maxItemRetries+1)
	}
	if want := []Range{{Start: 10, End: 20}}; !slices.Equal(pool.DroppedRanges(), want) {
		t.Errorf("DroppedRanges() = %v, want %v", pool.DroppedRanges(), want)
	}
	if got := pool.DroppedEntries(); got != 10 {
		t.Errorf("DroppedEntries() = %d, want 10", got)
	}
	if len(seen) != 20 {
		t.Errorf("delivered %d distinct indices, want 20", len(seen))
	}
}

func TestFetchRange_PermanentClientErrorNotRetried(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 10 {
			return nil, &StatusError{StatusCode: http.StatusForbidden, URL: "test"}
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 30, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	drainIndices(results)

	if n := source.requestsFrom(10); n != 1 {
		t.Errorf("requests from 10 = %d, want 1", n)
	}
	if want := []Range{{Start: 10, End: 20}}; !slices.Equal(pool.DroppedRanges(), want) {
		t.Errorf("DroppedRanges() = %v, want %v", pool.DroppedRanges(), want)
	}
}

func TestFetchRange_RateLimitedIsRetried(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 10 && attempt < 2 {
			return nil, &StatusError{StatusCode: http.StatusTooManyRequests, URL: "test"}
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 30, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	drainIndices(results)

	if n := source.requestsFrom(10); n != 3 {
		t.Errorf("requests from 10 = %d, want 3", n)
	}
	if ranges := pool.DroppedRanges(); len(ranges) != 0 {
		t.Errorf("DroppedRanges() = %v, want none", ranges)
	}
}

func TestFetchRange_GiveUpAfterPartialDeliveryRecordsRemainder(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 0 {
			return span(0, 3), nil
		}
		if start == 4 {
			return nil, errors.New("boom")
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 10, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	seen := drainIndices(results)

	if want := []Range{{Start: 4, End: 10}}; !slices.Equal(pool.DroppedRanges(), want) {
		t.Errorf("DroppedRanges() = %v, want %v", pool.DroppedRanges(), want)
	}
	if got := pool.DroppedEntries(); got != 6 {
		t.Errorf("DroppedEntries() = %d, want 6", got)
	}
	if len(seen) != 4 {
		t.Errorf("delivered %d distinct indices, want 4", len(seen))
	}
}

func TestFetchRange_RetryAfterRespectsContext(t *testing.T) {
	source := &scriptedSource{respond: func(start, end int64, attempt int) ([]RawEntry, error) {
		if start == 10 {
			return nil, &StatusError{StatusCode: http.StatusTooManyRequests, URL: "test", RetryAfter: time.Hour}
		}
		return span(start, end), nil
	}}
	pool := NewWorkerPool(source, 10, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	results := make(chan EntryBatch, 10)
	pool.FetchRange(ctx, 0, 30, results)
	drainIndices(results)

	if n := source.requestsFrom(10); n != 1 {
		t.Errorf("requests from 10 = %d, want 1", n)
	}
}

func TestFetchRange_ReturnsWithoutWaitingForTick(t *testing.T) {
	pool := NewWorkerPool(&fakeSource{}, 10, 4)

	results := make(chan EntryBatch, 10)
	began := time.Now()
	if err := pool.FetchRange(context.Background(), 0, 5, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	if elapsed := time.Since(began); elapsed > 250*time.Millisecond {
		t.Errorf("FetchRange took %v, want under 250ms", elapsed)
	}
}

func TestScaleStep(t *testing.T) {
	tests := []struct {
		name                string
		workers, maxWorkers int
		successes, failures int32
		want                int
	}{
		{"no requests", 1, 4, 0, 0, 0},
		{"clean window below max", 1, 4, 10, 0, 1},
		{"clean window at max", 4, 4, 10, 0, 0},
		{"exactly 10% failing", 1, 4, 9, 1, 0},
		{"just under 10% failing", 1, 4, 19, 1, 1},
		{"20% failing", 2, 4, 4, 1, 0},
		{"exactly 25% failing", 2, 4, 3, 1, -1},
		{"all failing at one worker", 1, 4, 0, 5, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scaleStep(tt.workers, tt.maxWorkers, tt.successes, tt.failures); got != tt.want {
				t.Errorf("scaleStep() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestFetchRange_DeliversEachIndexOnce(t *testing.T) {
	tests := []struct {
		name       string
		start, end int64
		batchSize  int
	}{
		{"aligned", 0, 1000, 10},
		{"unaligned start and end", 5, 1004, 10},
		{"batch larger than range", 0, 7, 256},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := NewWorkerPool(&fakeSource{}, tt.batchSize, 4)
			results := make(chan EntryBatch, 4)
			seen := make(chan map[int64]int)
			go func() { seen <- drainIndices(results) }()
			if err := pool.FetchRange(t.Context(), tt.start, tt.end, results); err != nil {
				t.Fatalf("FetchRange error: %v", err)
			}
			got := <-seen
			if len(got) != int(tt.end-tt.start) {
				t.Errorf("delivered %d distinct indices, want %d", len(got), tt.end-tt.start)
			}
			for i := tt.start; i < tt.end; i++ {
				if got[i] != 1 {
					t.Errorf("index %d delivered %d times, want 1", i, got[i])
				}
			}
		})
	}
}

// useBackoffUnit shortens retry waits for the rest of the test.
func useBackoffUnit(t *testing.T, d time.Duration) {
	t.Helper()
	saved := backoffUnit
	backoffUnit = d
	t.Cleanup(func() { backoffUnit = saved })
}

func TestFetchRange_DeadLogStopsRequesting(t *testing.T) {
	useBackoffUnit(t, time.Millisecond)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool := NewWorkerPool(NewClient(srv.URL, 5*time.Second, 3), 256, 4)
	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(ctx, 0, 100_000, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	drainIndices(results)

	if got := pool.DroppedEntries(); got != 100_000 {
		t.Errorf("DroppedEntries() = %d, want 100000", got)
	}
	if !pool.GaveUp() {
		t.Error("GaveUp() = false after a dead run, want true")
	}
	// deadLogDrops batches, each retried (retries+1)*(maxItemRetries+1) times, plus one in flight per worker.
	if n, bound := requests.Load(), int32(deadLogDrops*(3+1)*(maxItemRetries+1)+4); n > bound {
		t.Errorf("requests = %d, want at most %d", n, bound)
	}
}

func TestFetchRange_DeadLogBreakerRespectsRecovery(t *testing.T) {
	useBackoffUnit(t, time.Millisecond)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) <= 3 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"entries":[{"leaf_input":"dGVzdA==","extra_data":""}]}`))
	}))
	defer srv.Close()

	pool := NewWorkerPool(NewClient(srv.URL, 5*time.Second, 3), 1, 1)
	results := make(chan EntryBatch, 10)
	if err := pool.FetchRange(context.Background(), 0, 10, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	if seen := drainIndices(results); len(seen) != 10 {
		t.Errorf("delivered %d distinct indices, want 10", len(seen))
	}
	if pool.GaveUp() {
		t.Error("GaveUp() = true after a recovered run, want false")
	}
	if ranges := pool.DroppedRanges(); len(ranges) != 0 {
		t.Errorf("DroppedRanges() = %v, want none", ranges)
	}
}

func TestFetchRange_DeadLogBreakerTable(t *testing.T) {
	tests := []struct {
		name        string
		end         int64
		respond     func(start, end int64, attempt int) ([]RawEntry, error)
		wantDropped int64
		wantGaveUp  bool
		noRequestAt int64
	}{
		{
			name: "interleaved failures never trip",
			end:  300,
			respond: func(start, end int64, _ int) ([]RawEntry, error) {
				if (start/10)%3 == 2 {
					return nil, errors.New("boom")
				}
				return span(start, end), nil
			},
			wantDropped: 100,
			wantGaveUp:  false,
		},
		{
			name: "permanent 4xx on consecutive ranges never trips",
			end:  200,
			respond: func(start, end int64, _ int) ([]RawEntry, error) {
				if start < 60 {
					return nil, &StatusError{StatusCode: http.StatusForbidden, URL: "test"}
				}
				return span(start, end), nil
			},
			wantDropped: 60,
			wantGaveUp:  false,
		},
		{
			name: "transient failures trip and stop requests",
			end:  1000,
			respond: func(start, end int64, _ int) ([]RawEntry, error) {
				if start >= 300 {
					return nil, errors.New("boom")
				}
				return span(start, end), nil
			},
			wantDropped: 700,
			noRequestAt: 340,
			wantGaveUp:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := &scriptedSource{respond: tt.respond}
			pool := NewWorkerPool(source, 10, 1)
			results := make(chan EntryBatch, 1000)
			if err := pool.FetchRange(context.Background(), 0, tt.end, results); err != nil {
				t.Fatalf("FetchRange error: %v", err)
			}
			seen := drainIndices(results)

			if got := pool.DroppedEntries(); got != tt.wantDropped {
				t.Errorf("DroppedEntries() = %d, want %d", got, tt.wantDropped)
			}
			if got := pool.GaveUp(); got != tt.wantGaveUp {
				t.Errorf("GaveUp() = %v, want %v", got, tt.wantGaveUp)
			}
			if tt.noRequestAt > 0 {
				if n := source.requestsFrom(tt.noRequestAt); n != 0 {
					t.Errorf("requests from %d = %d, want 0 after breaker", tt.noRequestAt, n)
				}
			}
			covered := make([]int, tt.end)
			for idx, n := range seen {
				covered[idx] += n
			}
			for _, r := range pool.DroppedRanges() {
				for i := r.Start; i < r.End; i++ {
					covered[i]++
				}
			}
			for idx, n := range covered {
				if n != 1 {
					t.Fatalf("index %d covered %d times (delivered or dropped), want exactly once", idx, n)
				}
			}
		})
	}
}

func TestFetchRange_OverReturnedEntriesDeliveredOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var start, end int64
		fmt.Sscanf(r.URL.Query().Get("start")+" "+r.URL.Query().Get("end"), "%d %d", &start, &end)
		var b bytes.Buffer
		b.WriteString(`{"entries":[`)
		for i := range end - start + 1 + 5 {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"leaf_input":"%s","extra_data":""}`, base64.StdEncoding.EncodeToString([]byte{byte(start + i)}))
		}
		b.WriteString(`]}`)
		w.Write(b.Bytes())
	}))
	defer srv.Close()

	pool := NewWorkerPool(NewClient(srv.URL, 5*time.Second, 0), 4, 2)
	results := make(chan EntryBatch, 4)
	seen := make(chan map[int64]int)
	go func() { seen <- drainIndices(results) }()
	if err := pool.FetchRange(t.Context(), 0, 20, results); err != nil {
		t.Fatalf("FetchRange error: %v", err)
	}
	got := <-seen
	if len(got) != 20 {
		t.Errorf("delivered %d distinct indices, want 20", len(got))
	}
	for i, n := range got {
		if n != 1 {
			t.Errorf("index %d delivered %d times, want 1", i, n)
		}
	}
}
