package runner

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
	"github.com/TheArqsz/ct-hulhu/internal/loglist"
	"github.com/TheArqsz/ct-hulhu/internal/output"
	"github.com/TheArqsz/ct-hulhu/internal/updater"
)

const monitorStep = 100_000

type Runner struct {
	opts *Options
	step int64 // entries per monitor poll, 0 means monitorStep
}

func New(opts *Options) *Runner {
	return &Runner{opts: opts}
}

func (r *Runner) Run() error {
	if !r.opts.Silent {
		showBanner()
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		signal.Stop(sigChan)
		log.Warning("interrupt received, shutting down gracefully (second Ctrl+C forces exit)...")
		cancel()
	}()

	if r.opts.Update {
		return updater.Update(ctx, getVersion())
	}

	if !r.opts.DisableUpdateCheck && !r.opts.Silent {
		go func() {
			latest, err := updater.GetLatestVersion(ctx)
			if err != nil {
				return
			}
			if updater.IsNewer(getVersion(), latest) {
				log.Info("new version available: %s (current: %s) - run with -up to update", latest, getVersion())
			}
		}()
	}

	if r.opts.ListLogs {
		return r.listLogs(ctx)
	}
	if r.opts.Monitor {
		return r.monitor(ctx)
	}
	return r.scrape(ctx)
}

func (r *Runner) listLogs(ctx context.Context) error {
	timeout := time.Duration(r.opts.Timeout) * time.Second
	fetcher := loglist.NewFetcher(timeout)

	log.Info("fetching CT log list...")

	logList, err := fetcher.FetchDefault(ctx)
	if err != nil {
		return fmt.Errorf("fetching log list: %w", err)
	}

	logs := loglist.FilterLogs(logList, r.opts.LogState)

	if r.opts.JSON {
		for _, l := range logs {
			data, err := json.Marshal(map[string]any{
				"operator":    output.Sanitize(l.Operator),
				"description": output.Sanitize(l.Log.Description),
				"url":         l.Log.FullURL(),
				"type":        l.Type(),
				"state":       l.Log.CurrentState(),
				"mmd":         l.Log.MMD,
			})
			if err != nil {
				log.Debug("json marshal error: %v", err)
				continue
			}
			fmt.Println(string(data))
		}
	} else {
		writeLogTable(os.Stdout, logs)
		fmt.Printf("\nTotal: %d logs\n", len(logs))
	}

	return nil
}

func writeLogTable(w io.Writer, logs []loglist.LogWithOperator) {
	fmt.Fprintf(w, "%-12s %-8s %-50s %-20s %s\n", "STATE", "TYPE", "DESCRIPTION", "OPERATOR", "URL")
	fmt.Fprintln(w, strings.Repeat("-", 150))
	for _, l := range logs {
		fmt.Fprintf(w, "%-12s %-8s %-50s %-20s %s\n",
			l.Log.CurrentState(),
			l.Type(),
			truncate(output.Sanitize(l.Log.Description), 48),
			output.Sanitize(l.Operator),
			l.Log.FullURL(),
		)
	}
}

func (r *Runner) downloadsWholeLogs() bool {
	return r.opts.Count == 0 && !r.opts.FromEnd && r.opts.Start < 0
}

func (r *Runner) scrape(ctx context.Context) error {
	domains, err := r.collectDomains(os.Stdin)
	if err != nil {
		return err
	}

	targets, err := r.resolveLogTargets(ctx)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no CT logs to scrape - use -lu <url> to specify a log or omit to auto-discover")
	}
	if r.downloadsWholeLogs() {
		log.Warning("no -n, -from-end or -start: whole logs will be downloaded, use -from-end -n <count> to limit")
	}

	writer, err := output.NewWriter(r.opts.Output, r.opts.JSON, r.opts.Fields, r.opts.Resume, !r.opts.NoDedup)
	if err != nil {
		return err
	}
	defer func() { _ = writer.Close() }()

	parser := certparser.New(domains)

	if len(domains) > 0 {
		log.Info("filtering for domains: %s", strings.Join(domains, ", "))
	}

	scrapeErr := r.scrapeTargets(ctx, targets, parser, writer)
	if scrapeErr != nil && writer.Flush() != nil {
		return scrapeErr
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("closing output: %w", err)
	}
	if scrapeErr != nil {
		log.Info("%d results written", writer.Stats())
		return scrapeErr
	}

	log.Success("done - %d results written", writer.Stats())
	return nil
}

// maxScrapeLogs caps how many logs a scrape runs at once.
const maxScrapeLogs = 4

// scrapeTargets runs each log in its own goroutine. Logs that share a host run
// one at a time, so -rl and the connection count hold per host. A write
// failure cancels the others and is returned.
func (r *Runner) scrapeTargets(ctx context.Context, targets []logTarget, parser *certparser.Parser, writer *output.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	hostSems := make(map[string]chan struct{})
	for _, target := range targets {
		hostSems[hostKey(target.url)] = make(chan struct{}, 1)
	}
	slots := make(chan struct{}, maxScrapeLogs)

	var (
		mu          sync.Mutex
		wg          sync.WaitGroup
		failed      int
		dropped     int64
		interrupted bool
		writeErr    error
	)
	for _, target := range targets {
		hostSem := hostSems[hostKey(target.url)]
		wg.Go(func() {
			if !acquire(ctx, hostSem) {
				mu.Lock()
				interrupted = true
				mu.Unlock()
				return
			}
			defer release(hostSem)
			if !acquire(ctx, slots) {
				mu.Lock()
				interrupted = true
				mu.Unlock()
				return
			}
			defer release(slots)

			n, err := r.scrapeLog(ctx, target, parser, writer)

			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				dropped += n
				return
			}
			if werr := writer.Flush(); werr != nil {
				if writeErr == nil {
					writeErr = fmt.Errorf("writing output: %w", werr)
					cancel()
				}
				return
			}
			if ctx.Err() != nil {
				interrupted = true
				return
			}
			log.Warning("error scraping %s: %v", target.url, err)
			failed++
		})
	}
	wg.Wait()

	if writeErr != nil {
		return writeErr
	}
	if interrupted {
		return errors.New("interrupted before the scrape finished")
	}
	if failed == len(targets) {
		return fmt.Errorf("all %d logs failed", len(targets))
	}
	if len(r.opts.LogURL) == 0 {
		return nil
	}

	missing := failed + len(r.opts.LogURL) - len(targets)
	if dropped == 0 && missing == 0 {
		return nil
	}
	var parts []string
	if dropped > 0 {
		parts = append(parts, fmt.Sprintf("%d entries dropped", dropped))
	}
	if missing > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d logs failed", missing, len(r.opts.LogURL)))
	}
	return fmt.Errorf("incomplete: %s", strings.Join(parts, ", "))
}

// acquire takes a slot from sem unless ctx is done first. A cancelled ctx is
// checked even when a slot is free, as select picks among ready cases at random.
func acquire(ctx context.Context, sem chan struct{}) bool {
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	if ctx.Err() != nil {
		<-sem
		return false
	}
	return true
}

func release(sem chan struct{}) { <-sem }

// hostKey groups logs that share a server. Logs under one host are scraped one
// at a time.
func hostKey(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

// logLabel names a log in its progress lines, e.g. ct.example/logs/a.
func logLabel(rawURL string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(rawURL, "https://"), "http://"), "/")
}

type logTarget struct {
	url   string
	tiled bool
}

func (r *Runner) newSource(target logTarget) ctlog.Source {
	timeout := time.Duration(r.opts.Timeout) * time.Second
	var src interface {
		ctlog.Source
		SetRateLimit(perSecond int)
	}
	if target.tiled {
		src = ctlog.NewTiledSource(target.url, timeout, r.opts.Retries)
	} else {
		src = ctlog.NewClient(target.url, timeout, r.opts.Retries)
	}
	src.SetRateLimit(r.opts.RateLimit)
	return src
}

func (r *Runner) batchSize(target logTarget) int {
	if target.tiled {
		return ctlog.TileWidth
	}
	return r.opts.BatchSize
}

func (r *Runner) scrapeLog(ctx context.Context, target logTarget, parser *certparser.Parser, writer *output.Writer) (int64, error) {
	logURL := target.url
	label := logLabel(logURL)
	source := r.newSource(target)

	log.Info("connecting to %s", logURL)

	treeSize, err := source.TreeSize(ctx)
	if err != nil {
		return 0, fmt.Errorf("getting STH: %w", err)
	}

	log.Info("[%s] tree size: %d entries", label, treeSize)

	start, end := r.calculateRange(treeSize)
	if start >= end {
		log.Info("[%s] no entries to process", label)
		return 0, nil
	}

	totalEntries := end - start

	if r.opts.Resume {
		progress := r.loadProgress(logURL)
		if progress != nil && progress.LastIndex >= start {
			start = progress.LastIndex + 1
			if start >= end {
				log.Info("[%s] resume: all entries already processed", label)
				return 0, nil
			}
			totalEntries = end - start
			log.Info("[%s] resuming from entry %d (%d entries remaining)", label, start, totalEntries)
		} else {
			log.Info("[%s] resume: no saved state found, starting fresh", label)
		}
	}

	log.Info("[%s] scraping entries %d to %d (%d entries) with %d workers",
		label, start, end-1, totalEntries, r.opts.Workers)

	pool := ctlog.NewWorkerPool(source, r.batchSize(target), r.opts.Workers)
	pool.SetDebugLog(log.Debug)
	results := make(chan ctlog.EntryBatch, r.opts.Workers*2)

	var processed atomic.Int64
	startTime := time.Now()

	stopProgress := make(chan struct{})
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopProgress:
				return
			case <-ticker.C:
				done := processed.Load()
				if done == 0 {
					continue
				}
				elapsed := time.Since(startTime)
				rate := float64(done) / elapsed.Seconds()
				pct := float64(done) / float64(totalEntries) * 100
				log.Info("[%s] progress: %d/%d (%.1f%%) - %.0f entries/sec - %d results",
					label, done, totalEntries, pct, rate, writer.Stats())
			}
		}
	}()

	fetchCtx, cancelFetch := context.WithCancel(ctx)
	defer cancelFetch()
	fetchErr := make(chan error, 1)
	go func() {
		fetchErr <- pool.FetchRange(fetchCtx, start, end, results)
	}()

	parseSem := r.newParseSem()
	tracker := newIndexTracker(start)

	var lastSaveCount int64
	var parseFailed int64
	var writeErr error
	for batch := range results {
		if writeErr != nil {
			continue
		}
		parseFailed += r.parseBatch(batch, parser, writer, logURL, parseSem, &processed)
		if writeErr = writer.Flush(); writeErr != nil {
			writeErr = fmt.Errorf("writing output: %w", writeErr)
			cancelFetch()
			continue
		}
		tracker.add(batch.StartIndex, int64(len(batch.Entries)))

		if r.opts.Resume {
			current := processed.Load()
			if current-lastSaveCount >= 10000 {
				r.saveTracked(logURL, treeSize, tracker)
				lastSaveCount = current
			}
		}
	}

	close(stopProgress)
	<-progressDone

	if writeErr == nil {
		if err := writer.Flush(); err != nil {
			writeErr = fmt.Errorf("writing output: %w", err)
		}
	}

	if r.opts.Resume && r.saveTracked(logURL, treeSize, tracker) {
		log.Info("[%s] resume state saved to %s", label, r.stateFilePath(logURL))
	}

	err = <-fetchErr

	dropped := pool.DroppedEntries()
	if dropped > 0 {
		log.Warning("[%s] dropped %d entries due to fetch errors (%.1f%% of requested range)",
			label, dropped, float64(dropped)/float64(totalEntries)*100)
	}
	if pool.GaveUp() {
		log.Warning("[%s] giving up: batches kept failing, the rest of the range was not requested", label)
	}
	if parseFailed > 0 {
		log.Warning("failed to parse %d entries from %s", parseFailed, logURL)
	}
	log.Debug("fetch stats: %s", pool.ErrorInfo())

	if writeErr != nil {
		return dropped, writeErr
	}
	if err != nil {
		return dropped, err
	}
	if err := ctx.Err(); err != nil {
		return dropped, err
	}
	if processed.Load() == 0 {
		return dropped, errors.New("no entries fetched")
	}

	elapsed := time.Since(startTime)
	done := processed.Load()
	rate := float64(done) / elapsed.Seconds()
	log.Success("[%s] completed: %d entries in %v (%.0f entries/sec)",
		label, done, elapsed.Round(time.Second), rate)

	return dropped, nil
}

type indexTracker struct {
	first, next int64
	pending     map[int64]int64
}

func newIndexTracker(start int64) *indexTracker {
	return &indexTracker{first: start, next: start, pending: make(map[int64]int64)}
}

func (t *indexTracker) add(start, count int64) {
	t.pending[start] = start + count
	for end, ok := t.pending[t.next]; ok; end, ok = t.pending[t.next] {
		delete(t.pending, t.next)
		t.next = end
	}
}

func (r *Runner) saveTracked(logURL string, treeSize int64, t *indexTracker) bool {
	if t.next == t.first {
		return false
	}
	r.saveProgress(logURL, treeSize, t.next-1, t.next-t.first)
	return true
}

func (r *Runner) monitor(ctx context.Context) error {
	domains, err := r.collectDomains(os.Stdin)
	if err != nil {
		return err
	}

	targets, err := r.resolveLogTargets(ctx)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no CT logs to monitor - use -lu <url> to specify a log or omit to auto-discover")
	}

	writer, err := output.NewWriter(r.opts.Output, r.opts.JSON, r.opts.Fields, r.opts.Resume, !r.opts.NoDedup)
	if err != nil {
		return err
	}
	defer func() { _ = writer.Close() }()

	parser := certparser.New(domains)

	if len(domains) > 0 {
		log.Info("monitoring for domains: %s", strings.Join(domains, ", "))
	}

	pollInterval := time.Duration(r.opts.PollInterval) * time.Second

	logs, err := r.initMonitorLogs(ctx, targets)
	if err != nil {
		return err
	}

	if len(logs) == 0 {
		return fmt.Errorf("could not connect to any CT logs")
	}

	log.Info("monitoring %d log(s), polling every %vs (Ctrl+C to stop)", len(logs), r.opts.PollInterval)

	return r.monitorLogs(ctx, logs, parser, writer, pollInterval)
}

type monitorLog struct {
	source     ctlog.Source
	target     logTarget
	treeSize   int64
	gaps       []ctlog.Range
	saveWarned bool
}

// initMonitorLogs leaves out a log whose tree size is needed and cannot be
// reached. With -resume, a log with saved state is kept without asking it.
func (r *Runner) initMonitorLogs(ctx context.Context, targets []logTarget) ([]monitorLog, error) {
	found := make([]*monitorLog, len(targets))
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Go(func() {
			found[i], errs[i] = r.initMonitorLog(ctx, target)
		})
	}
	wg.Wait()

	var logs []monitorLog
	for i, l := range found {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if l != nil {
			logs = append(logs, *l)
		}
	}
	return logs, nil
}

// initMonitorLog returns nil and no error for a log that is skipped.
func (r *Runner) initMonitorLog(ctx context.Context, target logTarget) (*monitorLog, error) {
	saved, loadErr := r.loadMonitorState(target.url)
	if loadErr != nil && r.opts.Resume {
		return nil, loadErr
	}
	l := &monitorLog{source: r.newSource(target), target: target}
	if r.opts.Resume && saved != nil {
		l.treeSize, l.gaps = saved.Position, saved.Gaps
		log.Debug("[%s] resuming at position %d", truncate(target.url, 50), l.treeSize)
		return l, nil
	}

	treeSize, err := l.source.TreeSize(ctx)
	if err != nil {
		log.Warning("skipping %s: %v", target.url, err)
		return nil, nil
	}
	l.treeSize = treeSize
	log.Debug("[%s] starting at tree size %d", truncate(target.url, 50), treeSize)

	switch {
	case loadErr != nil:
		log.Warning("replacing saved state: %v", loadErr)
	case saved != nil:
		if n := max(treeSize-saved.Position, 0) + countEntries(saved.Gaps); n > 0 {
			log.Warning("[%s] skipping %d entries not fetched by an earlier run, -resume would have fetched them",
				target.url, n)
		}
	}
	if err := r.saveMonitorPos(l, l.treeSize, nil); err != nil {
		return nil, err
	}
	return l, nil
}

// saveMonitorPos fails only with -resume. Otherwise it warns once per log.
func (r *Runner) saveMonitorPos(l *monitorLog, pos int64, gaps []ctlog.Range) error {
	err := r.saveMonitorState(monitorState{
		LogURL:   l.target.url,
		Tiled:    l.target.tiled,
		Position: pos,
		Gaps:     gaps,
	})
	switch {
	case err == nil:
	case r.opts.Resume:
		return fmt.Errorf("saving monitor state: %w", err)
	case !l.saveWarned:
		l.saveWarned = true
		log.Warning("[%s] cannot save monitor state: %v", l.target.url, err)
	}
	return nil
}

// monitorLogs polls each log on its own schedule until ctx is done. A write
// error in any log cancels the others and is returned.
func (r *Runner) monitorLogs(ctx context.Context, logs []monitorLog, parser *certparser.Parser, writer *output.Writer, interval time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	missing := make([]int64, len(logs))
	errs := make([]error, len(logs))
	var wg sync.WaitGroup
	for i, l := range logs {
		wg.Go(func() {
			missing[i], errs[i] = r.followLog(ctx, l, parser, writer, interval)
			if errs[i] != nil {
				cancel()
			}
		})
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	var unrecovered int64
	for _, n := range missing {
		unrecovered += n
	}
	if unrecovered > 0 {
		log.Warning("monitor stopped with %d failed entries not recovered, -resume retries those that were saved", unrecovered)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("closing output: %w", err)
	}
	log.Success("monitor stopped - %d results written", writer.Stats())
	return nil
}

// followLog polls without waiting while it is catching up. It returns the
// number of entries still unrecovered when ctx is done.
func (r *Runner) followLog(ctx context.Context, l monitorLog, parser *certparser.Parser, writer *output.Writer, interval time.Duration) (int64, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	p, retry := monitorPos{pos: l.treeSize, gaps: l.gaps}, true
	for {
		prev := p
		var again bool
		p, again = r.pollLog(ctx, l.source, l.target, p, retry, parser, writer)
		if err := writer.Flush(); err != nil {
			return countEntries(p.gaps), fmt.Errorf("writing output: %w", err)
		}
		if p.pos != prev.pos || !slices.Equal(p.gaps, prev.gaps) {
			if err := writer.Sync(); err != nil {
				return countEntries(p.gaps), fmt.Errorf("writing output: %w", err)
			}
			if err := r.saveMonitorPos(&l, p.pos, p.gaps); err != nil {
				return countEntries(p.gaps), err
			}
		}
		if again && ctx.Err() == nil {
			select {
			case <-ticker.C:
				retry = true
			default:
				retry = false
			}
			continue
		}
		select {
		case <-ctx.Done():
			return countEntries(p.gaps), nil
		case <-ticker.C:
			retry = true
		}
	}
}

type monitorPos struct {
	pos         int64
	gaps        []ctlog.Range
	retryFrom   int64
	shrunk      bool
	unreachable bool
}

// pollLog fetches up to one step of new entries and, if retry is set, up to one
// step of the gaps left by earlier polls. It returns the state to continue from
// and whether to poll again without waiting.
func (r *Runner) pollLog(
	ctx context.Context,
	source ctlog.Source,
	target logTarget,
	p monitorPos,
	retry bool,
	parser *certparser.Parser,
	writer *output.Writer,
) (monitorPos, bool) {
	logURL := target.url
	newSize, err := source.TreeSize(ctx)
	if ctx.Err() != nil {
		return p, false
	}
	if err != nil {
		report := log.Debug
		if !p.unreachable {
			report = log.Warning
		}
		report("poll error for %s: %v", logURL, err)
		p.unreachable = true
		return p, false
	}

	next := p
	next.unreachable = false
	next.shrunk = newSize < p.pos
	if next.shrunk && !p.shrunk {
		log.Warning("[%s] tree size %d is behind position %d, waiting for it to catch up",
			logURL, newSize, p.pos)
	}

	step := cmp.Or(r.step, monitorStep)
	var retried []ctlog.Range
	keep := p.gaps
	if retry {
		retried, keep, next.retryFrom = takeRetry(p.gaps, p.retryFrom, step)
	}

	pending := slices.Clone(retried)
	if newSize > p.pos {
		log.Info("[%s] %d new entries (tree %d -> %d)",
			logURL, newSize-p.pos, p.pos, newSize)
		next.pos = stepEnd(p.pos, newSize, step, int64(r.batchSize(target)))
		pending = append(pending, ctlog.Range{Start: p.pos, End: next.pos})
	}
	pending = mergeRanges(pending)

	var failed []ctlog.Range
	for _, rg := range pending {
		if ctx.Err() != nil {
			break
		}
		failed = append(failed, r.fetchAndProcess(ctx, source, target, rg.Start, rg.End, parser, writer)...)
	}
	_ = writer.Flush()
	if ctx.Err() != nil {
		return p, false
	}

	if len(failed) > 0 {
		log.Warning("[%s] %d entries not fetched, will retry", logURL, countEntries(failed))
	} else if len(retried) > 0 {
		log.Info("[%s] fetched %d previously failed entries", logURL, countEntries(retried))
	}
	next.gaps = mergeRanges(append(slices.Clone(keep), failed...))
	fetched := countEntries(pending) - countEntries(failed)
	return next, next.pos < newSize && fetched > 0
}

// stepEnd returns where a catch-up step from pos ends. A step cut short by
// step is rounded down to a batch boundary so the next one does not refetch
// the batch it split, unless that would leave no progress.
func stepEnd(pos, newSize, step, batch int64) int64 {
	end := pos + step
	if end >= newSize {
		return newSize
	}
	if batch > 1 {
		if aligned := end / batch * batch; aligned > pos {
			return aligned
		}
	}
	return end
}

// takeRetry picks up to limit entries from gaps in index order, starting at from
// and wrapping, so a range that keeps failing cannot starve later ones. It
// returns them, the remaining gaps and where the next call should start.
func takeRetry(gaps []ctlog.Range, from, limit int64) (retry, keep []ctlog.Range, next int64) {
	var ahead, behind []ctlog.Range
	for _, g := range mergeRanges(slices.Clone(gaps)) {
		if g.End > from {
			ahead = append(ahead, ctlog.Range{Start: max(g.Start, from), End: g.End})
		}
		if g.Start < from {
			behind = append(behind, ctlog.Range{Start: g.Start, End: min(g.End, from)})
		}
	}

	next = from
	for _, g := range slices.Concat(ahead, behind) {
		end := g.Start + min(limit, g.End-g.Start)
		if end > g.Start {
			retry = append(retry, ctlog.Range{Start: g.Start, End: end})
			limit -= end - g.Start
			next = end
		}
		if end < g.End {
			keep = append(keep, ctlog.Range{Start: end, End: g.End})
		}
	}
	return retry, mergeRanges(keep), next
}

// mergeRanges sorts rs in place and coalesces overlapping or adjacent ranges.
func mergeRanges(rs []ctlog.Range) []ctlog.Range {
	slices.SortFunc(rs, func(a, b ctlog.Range) int { return cmp.Compare(a.Start, b.Start) })
	var out []ctlog.Range
	for _, rg := range rs {
		if n := len(out); n > 0 && rg.Start <= out[n-1].End {
			out[n-1].End = max(out[n-1].End, rg.End)
			continue
		}
		out = append(out, rg)
	}
	return out
}

func countEntries(rs []ctlog.Range) int64 {
	var n int64
	for _, rg := range rs {
		n += rg.End - rg.Start
	}
	return n
}

func (r *Runner) fetchAndProcess(
	ctx context.Context,
	source ctlog.Source,
	target logTarget,
	start, end int64,
	parser *certparser.Parser,
	writer *output.Writer,
) []ctlog.Range {
	logURL := target.url
	pool := ctlog.NewWorkerPool(source, r.batchSize(target), r.opts.Workers)
	pool.SetDebugLog(log.Debug)
	results := make(chan ctlog.EntryBatch, r.opts.Workers*2)

	fetchErr := make(chan error, 1)
	go func() {
		fetchErr <- pool.FetchRange(ctx, start, end, results)
	}()

	parseSem := r.newParseSem()

	var parseFailed int64
	for batch := range results {
		parseFailed += r.parseBatch(batch, parser, writer, logURL, parseSem, nil)
	}

	if parseFailed > 0 {
		log.Warning("failed to parse %d entries from %s", parseFailed, logURL)
	}
	if err := <-fetchErr; err != nil {
		log.Debug("fetch error for %s: %v", logURL, err)
	}
	if pool.GaveUp() {
		log.Warning("giving up on %s: batches kept failing, the rest of the range was not requested", logURL)
	}
	return pool.DroppedRanges()
}

func (r *Runner) newParseSem() chan struct{} {
	n := r.opts.ParseWorkers
	if n <= 0 {
		n = runtime.GOMAXPROCS(0)
	}
	return make(chan struct{}, n)
}

func (r *Runner) parseBatch(batch ctlog.EntryBatch, parser *certparser.Parser, writer *output.Writer, logURL string, parseSem chan struct{}, counter *atomic.Int64) int64 {
	var wg sync.WaitGroup
	var failed atomic.Int64
	for i, entry := range batch.Entries {
		wg.Add(1)
		parseSem <- struct{}{}
		go func(e ctlog.RawEntry, idx int64) {
			defer func() { <-parseSem }()
			defer wg.Done()
			if counter != nil {
				defer counter.Add(1)
			}
			result, err := parser.ParseEntry(e, idx, logURL)
			if err != nil {
				failed.Add(1)
				log.Debug("parse error at entry %d: %v", idx, err)
				return
			}
			if result != nil {
				writer.WriteResult(result)
			}
		}(entry, batch.StartIndex+int64(i))
	}
	wg.Wait()
	return failed.Load()
}

func (r *Runner) collectDomains(stdin io.Reader) ([]string, error) {
	var domains []string
	for _, d := range r.opts.Domain {
		if d != "-" {
			domains = append(domains, d)
			continue
		}
		stdinDomains, err := readLines(stdin)
		if err != nil {
			return nil, fmt.Errorf("reading domains from stdin: %w", err)
		}
		if len(stdinDomains) == 0 {
			return nil, fmt.Errorf("stdin contains no domains")
		}
		domains = append(domains, stdinDomains...)
	}

	if r.opts.DomainFile != "" {
		fileDomains, err := readLinesFromFile(r.opts.DomainFile)
		if err != nil {
			return nil, fmt.Errorf("reading domain file: %w", err)
		}
		if len(fileDomains) == 0 {
			return nil, fmt.Errorf("domain file %s contains no domains", r.opts.DomainFile)
		}
		domains = append(domains, fileDomains...)
	}

	for i, d := range domains {
		n, err := certparser.NormalizeDomain(d)
		if err != nil {
			return nil, err
		}
		domains[i] = n
	}

	return domains, nil
}

func (r *Runner) probeLog(ctx context.Context, url string) (logTarget, error) {
	timeout := time.Duration(r.opts.Timeout) * time.Second
	var lastErr error
	for _, retries := range []int{0, r.opts.Retries} {
		_, err := ctlog.NewTiledSource(url, timeout, retries).TreeSize(ctx)
		if err == nil {
			return logTarget{url: url, tiled: true}, nil
		}

		_, err = ctlog.NewClient(url, timeout, retries).TreeSize(ctx)
		if err == nil {
			return logTarget{url: url}, nil
		}
		lastErr = err
	}
	return logTarget{}, fmt.Errorf("%s: no checkpoint or get-sth response (for a static-ct-api log, pass the monitoring URL shown by -ls): %w", url, lastErr)
}

// normalizeLogURL adds the https scheme to a -lu value that lacks one.
func normalizeLogURL(u string) string {
	switch {
	case strings.HasPrefix(u, "https://"):
		return u
	case strings.HasPrefix(u, "http://"):
		log.Warning("upgrading %s to HTTPS", u)
		return "https://" + strings.TrimPrefix(u, "http://")
	default:
		return "https://" + u
	}
}

// logSet tracks log URLs by their form without a trailing slash, so one log
// named twice is scraped once. A URL that is not a duplicate is kept as given.
type logSet map[string]string

// add records u and returns the URL first recorded for the same log, and
// whether u was already present.
func (s logSet) add(u string) (first string, dup bool) {
	key := strings.TrimSuffix(u, "/")
	if first, ok := s[key]; ok {
		return first, true
	}
	s[key] = u
	return u, false
}

func (r *Runner) resolveLogTargets(ctx context.Context) ([]logTarget, error) {
	if len(r.opts.LogURL) > 0 {
		var targets []logTarget
		seen := make(logSet)
		for _, raw := range r.opts.LogURL {
			u := normalizeLogURL(raw)
			if first, dup := seen.add(u); dup {
				log.Warning("skipping %s: same log as %s", u, first)
				continue
			}
			target, err := r.probeLog(ctx, u)
			if err != nil {
				saved, ok := logTarget{}, false
				if r.opts.Monitor && r.opts.Resume {
					saved, ok = r.savedTarget(u)
				}
				if !ok {
					log.Warning("skipping %v", err)
					continue
				}
				log.Warning("following from saved state: %v", err)
				target = saved
			}
			targets = append(targets, target)
		}
		return targets, nil
	}

	log.Info("auto-discovering CT logs...")

	timeout := time.Duration(r.opts.Timeout) * time.Second
	fetcher := loglist.NewFetcher(timeout)

	logList, err := fetcher.FetchDefault(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetching log list: %w", err)
	}

	logs := loglist.FilterLogs(logList, r.opts.LogState)
	selected := len(logs)
	if r.opts.Monitor && r.opts.Resume {
		logs = r.addSavedLogs(logs, loglist.FilterLogs(logList, "all"))
	}
	if len(logs) == 0 {
		return nil, fmt.Errorf("no logs found matching state filter '%s'", r.opts.LogState)
	}

	log.Info("found %d %s CT logs", selected, r.opts.LogState)
	if n := len(logs) - selected; n > 0 {
		log.Info("also following %d log(s) with saved state", n)
	}

	var targets []logTarget
	seen := make(logSet)
	for _, l := range logs {
		u := l.Log.FullURL()
		if first, dup := seen.add(u); dup {
			log.Warning("skipping %s: same log as %s", u, first)
			continue
		}
		targets = append(targets, logTarget{url: u, tiled: l.Tiled})
	}

	return targets, nil
}

func (r *Runner) addSavedLogs(selected, all []loglist.LogWithOperator) []loglist.LogWithOperator {
	seen := make(map[string]bool)
	for _, l := range selected {
		seen[l.Log.FullURL()] = true
	}
	for _, l := range all {
		url := l.Log.FullURL()
		if seen[url] {
			continue
		}
		// An unreadable file counts, so that loading it reports the error.
		if _, err := os.Stat(r.monitorStatePath(url)); !errors.Is(err, fs.ErrNotExist) {
			selected = append(selected, l)
		}
	}
	return selected
}

// savedTarget also reports true for a state file that cannot be loaded, so that
// initMonitorLogs fails on it instead of the log being skipped.
func (r *Runner) savedTarget(url string) (logTarget, bool) {
	saved, err := r.loadMonitorState(url)
	switch {
	case err != nil:
		return logTarget{url: url}, true
	case saved == nil:
		return logTarget{}, false
	}
	return logTarget{url: url, tiled: saved.Tiled}, true
}

func (r *Runner) calculateRange(treeSize int64) (start, end int64) {
	if r.opts.FromEnd {
		end = treeSize
		if r.opts.Count > 0 {
			start = max(end-r.opts.Count, 0)
		} else if r.opts.Start >= 0 {
			start = r.opts.Start
		} else {
			start = max(0, treeSize-10000)
		}
	} else {
		if r.opts.Start >= 0 {
			start = r.opts.Start
		}
		if r.opts.Count > 0 {
			end = min(start+r.opts.Count, treeSize)
		} else {
			end = treeSize
		}
	}
	return start, end
}

func (r *Runner) loadProgress(logURL string) *ctlog.ScrapeProgress {
	path := r.stateFilePath(logURL)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var progress ctlog.ScrapeProgress
	if err := json.Unmarshal(data, &progress); err != nil {
		return nil
	}
	return &progress
}

func (r *Runner) saveProgress(logURL string, treeSize, lastIndex, entriesDone int64) {
	progress := ctlog.ScrapeProgress{
		LogURL:      logURL,
		TreeSize:    treeSize,
		LastIndex:   lastIndex,
		EntriesDone: entriesDone,
		LastUpdated: time.Now(),
	}

	data, err := json.Marshal(progress)
	if err != nil {
		log.Warning("failed to marshal progress: %v", err)
		return
	}

	if err := os.MkdirAll(r.opts.StateDir, 0o700); err != nil {
		log.Warning("failed to create state directory: %v", err)
		return
	}

	if err := writeFileAtomic(r.stateFilePath(logURL), data); err != nil {
		log.Warning("failed to write resume state: %v", err)
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (r *Runner) stateFilePath(logURL string) string {
	return filepath.Join(r.opts.StateDir, stateFileName(logURL)+".state.json")
}

func stateFileName(logURL string) string {
	return strings.NewReplacer(
		"https://", "",
		"http://", "",
		"/", "_",
		":", "_",
	).Replace(logURL)
}

func readLinesFromFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	return readLines(f)
}

func readLines(src io.Reader) ([]string, error) {
	var lines []string
	scanner := bufio.NewScanner(src)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines, scanner.Err()
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	n, suffix := maxLen, ""
	if maxLen >= 3 {
		n, suffix = maxLen-2, ".."
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + suffix
}
