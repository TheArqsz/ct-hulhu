package ctlog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type EntryBatch struct {
	StartIndex int64
	Entries    []RawEntry
}

type WorkerPool struct {
	source     Source
	batchSize  int
	maxWorkers int

	errCount     atomic.Int32
	successCount atomic.Int32
	debugLog     func(format string, args ...any)

	mu      sync.Mutex
	dropped []Range
}

// Range is a half-open span of entry indices [Start, End).
type Range struct {
	Start, End int64
}

func NewWorkerPool(source Source, batchSize, maxWorkers int) *WorkerPool {
	return &WorkerPool{
		source:     source,
		batchSize:  batchSize,
		maxWorkers: maxWorkers,
	}
}

func (wp *WorkerPool) SetDebugLog(fn func(format string, args ...any)) {
	wp.debugLog = fn
}

func (wp *WorkerPool) DroppedRanges() []Range {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	return slices.Clone(wp.dropped)
}

func (wp *WorkerPool) DroppedEntries() int64 {
	var n int64
	for _, r := range wp.DroppedRanges() {
		n += r.End - r.Start
	}
	return n
}

func (wp *WorkerPool) dropRange(r Range) {
	wp.mu.Lock()
	defer wp.mu.Unlock()
	wp.dropped = append(wp.dropped, r)
}

func (wp *WorkerPool) debug(format string, args ...any) {
	if wp.debugLog != nil {
		wp.debugLog(format, args...)
	}
}

type workItem struct {
	start, end int64
}

const maxItemRetries = 3

func (wp *WorkerPool) FetchRange(ctx context.Context, start, end int64, results chan<- EntryBatch) error {
	defer close(results)

	if start >= end {
		return nil
	}

	work := make(chan workItem, wp.maxWorkers*2)

	go func() {
		defer close(work)
		batchSize := int64(wp.batchSize)
		for pos := start; pos < end; {
			batchEnd := min((pos/batchSize+1)*batchSize, end) - 1
			select {
			case work <- workItem{start: pos, end: batchEnd}:
			case <-ctx.Done():
				return
			}
			pos = batchEnd + 1
		}
	}()

	exited := make(chan struct{}, wp.maxWorkers)
	live := 0
	spawn := func() {
		live++
		go wp.worker(ctx, work, results, exited)
	}
	for range min(1, wp.maxWorkers) {
		spawn()
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for live > 0 {
		select {
		case <-exited:
			live--
		case <-ticker.C:
			successes := wp.successCount.Load()
			failures := wp.errCount.Load()

			total := successes + failures
			if live < wp.maxWorkers && total > 0 {
				errorRate := float64(failures) / float64(total)
				if errorRate < 0.1 {
					wp.debug("ramping up: %d -> %d workers (error rate: %.1f%%)",
						live, live+1, errorRate*100)
					spawn()
				}
			}
		}
	}
	return ctx.Err()
}

func (wp *WorkerPool) worker(
	ctx context.Context,
	work <-chan workItem,
	results chan<- EntryBatch,
	exited chan<- struct{},
) {
	defer func() { exited <- struct{}{} }()

	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-work:
			if !ok {
				return
			}
			wp.fetchWithRetry(ctx, item, results)
		}
	}
}

func (wp *WorkerPool) fetchWithRetry(
	ctx context.Context,
	item workItem,
	results chan<- EntryBatch,
) {
	currentStart := item.start
	failures := 0

	for currentStart <= item.end {
		if ctx.Err() != nil {
			return
		}

		entries, err := wp.source.Entries(ctx, currentStart, item.end)
		if ctx.Err() != nil {
			return
		}

		if err == nil && len(entries) > 0 {
			wp.successCount.Add(1)
			failures = 0
			wp.debug("batch [%d-%d] fetched %d entries", currentStart, currentStart+int64(len(entries))-1, len(entries))
			select {
			case results <- EntryBatch{StartIndex: currentStart, Entries: entries}:
			case <-ctx.Done():
				return
			}
			currentStart += int64(len(entries))
			continue
		}

		if err == nil {
			err = errors.New("empty response")
		}
		wp.errCount.Add(1)
		failures++

		if isPermanent(err) || failures > maxItemRetries {
			wp.dropRange(Range{Start: currentStart, End: item.end + 1})
			wp.debug("batch [%d-%d] failed, dropping: %v", currentStart, item.end, err)
			return
		}

		wp.debug("batch [%d-%d] failed, retrying (%d/%d): %v", currentStart, item.end, failures, maxItemRetries, err)
		if sleep(ctx, retryAfter(err)) != nil {
			return
		}
	}
}

func (wp *WorkerPool) ErrorInfo() string {
	failures := wp.errCount.Load()
	successes := wp.successCount.Load()
	total := failures + successes
	if total == 0 {
		return "no requests made"
	}
	return fmt.Sprintf("%d errors / %d total requests (%.1f%% error rate)",
		failures, total, float64(failures)/float64(total)*100)
}
