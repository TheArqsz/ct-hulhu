package runner

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/TheArqsz/ct-hulhu/internal/output"
)

// inflight records the highest number of get-entries requests in progress at
// once across the logs it serves.
type inflight struct {
	cur, peak atomic.Int32
}

func (f *inflight) respond(int64, int64) int {
	n := f.cur.Add(1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	f.cur.Add(-1)
	return http.StatusOK
}

// newSharedHostLogs serves n logs from one httptest server under /logN paths,
// so they share a url.Host.
func newSharedHostLogs(t *testing.T, n int, treeSize int64, leaf string, respond func(int64, int64) int) []logTarget {
	t.Helper()
	backend := newFakeLog(t, treeSize, leaf, respond)
	mux := http.NewServeMux()
	for i := range n {
		prefix := fmt.Sprintf("/log%d", i)
		mux.Handle(prefix+"/", http.StripPrefix(prefix, backend.srv.Config.Handler))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	targets := make([]logTarget, n)
	for i := range targets {
		targets[i] = logTarget{url: fmt.Sprintf("%s/log%d", srv.URL, i)}
	}
	return targets
}

// scrapeWith runs scrapeTargets into opts.Output and closes the writer, so the
// file is complete when it returns.
func scrapeWith(t *testing.T, ctx context.Context, opts *Options, targets []logTarget) error {
	t.Helper()
	configureLogger(true, false, true)
	writer, err := output.NewWriter(opts.Output, false, "domains", false, !opts.NoDedup)
	if err != nil {
		t.Fatal(err)
	}
	scrapeErr := New(opts).scrapeTargets(ctx, targets, certparser.New(nil), writer)
	if err := writer.Close(); err != nil && scrapeErr == nil {
		t.Fatal(err)
	}
	return scrapeErr
}

func concurrencyOptions(t *testing.T) *Options {
	t.Helper()
	return &Options{
		Start:     -1,
		Timeout:   5,
		BatchSize: 10,
		Workers:   1,
		StateDir:  t.TempDir(),
		Output:    filepath.Join(t.TempDir(), "out.txt"),
	}
}

func readLinesSorted(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	slices.Sort(lines)
	return lines
}

func TestScrapeTargets_HostConcurrency(t *testing.T) {
	const treeSize = 40
	tests := []struct {
		name       string
		sharedHost bool
		wantPeak   func(peak int32) bool
		desc       string
	}{
		{
			name:       "same host logs never overlap",
			sharedHost: true,
			wantPeak:   func(peak int32) bool { return peak == 1 },
			desc:       "peak in-flight requests to one host = 1",
		},
		{
			name:       "different host logs overlap",
			sharedHost: false,
			wantPeak:   func(peak int32) bool { return peak >= 2 },
			desc:       "peak in-flight requests across hosts >= 2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var f inflight
			var targets []logTarget
			if tc.sharedHost {
				targets = newSharedHostLogs(t, 3, treeSize, "", f.respond)
			} else {
				for range 3 {
					srv := newFakeCTLog(t, treeSize, f.respond)
					targets = append(targets, logTarget{url: srv.srv.URL})
				}
			}
			opts := concurrencyOptions(t)
			if err := scrapeWith(t, context.Background(), opts, targets); err != nil {
				t.Fatalf("scrapeTargets() error: %v", err)
			}
			if peak := f.peak.Load(); !tc.wantPeak(peak) {
				t.Errorf("peak in-flight = %d, want %s", peak, tc.desc)
			}
		})
	}
}

func TestScrapeTargets_ConcurrentOutputMatchesSet(t *testing.T) {
	const treeSize = 20
	leaf := func(name string) string {
		return certLeafNamesB64(t, name, "shared.example")
	}
	tests := []struct {
		name string
		logs []string
	}{
		{name: "distinct hosts", logs: []string{"a.example", "b.example", "c.example"}},
		{name: "one log", logs: []string{"solo.example"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var targets []logTarget
			want := []string{"shared.example"}
			for _, d := range tc.logs {
				srv := newFakeLog(t, treeSize, leaf(d), okStatus)
				targets = append(targets, logTarget{url: srv.srv.URL})
				want = append(want, d)
			}
			opts := concurrencyOptions(t)
			if err := scrapeWith(t, context.Background(), opts, targets); err != nil {
				t.Fatalf("scrapeTargets() error: %v", err)
			}
			slices.Sort(want)
			if got := readLinesSorted(t, opts.Output); !slices.Equal(got, want) {
				t.Errorf("output lines = %q, want %q", got, want)
			}
		})
	}
}

func TestScrapeTargets_ResumeStatePerLog(t *testing.T) {
	const treeSize = 40
	var targets []logTarget
	for range 3 {
		srv := newFakeCTLog(t, treeSize, func(int64, int64) int { return http.StatusOK })
		targets = append(targets, logTarget{url: srv.srv.URL})
	}
	opts := concurrencyOptions(t)
	opts.Resume = true
	if err := scrapeWith(t, context.Background(), opts, targets); err != nil {
		t.Fatalf("scrapeTargets() error: %v", err)
	}
	r := &Runner{opts: opts}
	for _, target := range targets {
		p := r.loadProgress(target.url)
		if p == nil || p.LastIndex != treeSize-1 || p.EntriesDone != treeSize {
			t.Errorf("progress for %s = %+v, want LastIndex %d, EntriesDone %d", target.url, p, treeSize-1, treeSize)
		}
	}
}

func TestScrapeTargets_Aggregation(t *testing.T) {
	const treeSize = 40
	ok := func(int64, int64) int { return http.StatusOK }
	fail := func(int64, int64) int { return http.StatusInternalServerError }
	tests := []struct {
		name    string
		named   bool
		fail    int // how many of the three logs always fail
		wantErr string
	}{
		{name: "all fail", named: false, fail: 3, wantErr: "all 3 logs failed"},
		{name: "all fail named", named: true, fail: 3, wantErr: "all 3 logs failed"},
		{name: "some fail named", named: true, fail: 2, wantErr: "incomplete: 2 of 3 logs failed"},
		{name: "some fail auto-discovered", named: false, fail: 2, wantErr: ""},
		{name: "none fail named", named: true, fail: 0, wantErr: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var targets []logTarget
			for i := range 3 {
				respond := ok
				if i < tc.fail {
					respond = fail
				}
				srv := newFakeCTLog(t, treeSize, respond)
				targets = append(targets, logTarget{url: srv.srv.URL})
			}
			opts := concurrencyOptions(t)
			if tc.named {
				for _, target := range targets {
					opts.LogURL = append(opts.LogURL, target.url)
				}
			}
			err := scrapeWith(t, context.Background(), opts, targets)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("scrapeTargets() error: %v", err)
			case tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr):
				t.Errorf("scrapeTargets() = %v, want %s", err, tc.wantErr)
			}
		})
	}
}

func TestScrapeTargets_InterruptSavesEveryLog(t *testing.T) {
	const treeSize = 40
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel only once every log has been served its batch at 20, so each one
	// has already delivered batches 0 and 10 and has state to save.
	var reached atomic.Int32
	const logs = 3
	var targets []logTarget
	for range logs {
		srv := newFakeCTLog(t, treeSize, func(start, _ int64) int {
			if start == 20 && reached.Add(1) == logs {
				cancel()
			}
			return http.StatusOK
		})
		targets = append(targets, logTarget{url: srv.srv.URL})
	}
	opts := concurrencyOptions(t)
	opts.Resume = true

	err := scrapeWith(t, ctx, opts, targets)
	if err == nil || err.Error() != "interrupted before the scrape finished" {
		t.Fatalf("scrapeTargets() = %v, want interrupted before the scrape finished", err)
	}
	r := &Runner{opts: opts}
	for _, target := range targets {
		if p := r.loadProgress(target.url); p == nil {
			t.Errorf("no resume state saved for %s", target.url)
		}
	}
}

func TestScrapeTargets_WriteErrorCancelsOtherLogs(t *testing.T) {
	requireDevFull(t)
	const treeSize = 40
	release := make(chan struct{})
	writing := newFakeLog(t, treeSize, certLeafB64(t), okStatus)
	stalled := newFakeLog(t, treeSize, certLeafB64(t), func(int64, int64) int {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
		return http.StatusOK
	})
	// Registered after the server so it runs first: Cleanup is LIFO and
	// httptest's Close waits for the blocked handler.
	t.Cleanup(func() { close(release) })

	opts := concurrencyOptions(t)
	opts.Output = fullDevice
	targets := []logTarget{{url: writing.srv.URL}, {url: stalled.srv.URL}}

	start := time.Now()
	err := scrapeWith(t, context.Background(), opts, targets)
	if !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "writing output") {
		t.Errorf("scrapeTargets() = %v, want a writing output error wrapping ENOSPC", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("scrapeTargets() took %v after a write failure, want the other log cancelled", elapsed)
	}
}

func TestHostKeyAndLogLabel(t *testing.T) {
	tests := []struct {
		url       string
		wantHost  string
		wantLabel string
	}{
		{"https://ct.example/logs/a/", "ct.example", "ct.example/logs/a"},
		{"https://ct.example/logs/b", "ct.example", "ct.example/logs/b"},
		{"https://ct.example:8443/logs/a/", "ct.example:8443", "ct.example:8443/logs/a"},
		{"http://ct.example/logs/a/", "ct.example", "ct.example/logs/a"},
		{"https://ct.example/", "ct.example", "ct.example"},
	}
	for _, tc := range tests {
		t.Run(tc.url, func(t *testing.T) {
			if got := hostKey(tc.url); got != tc.wantHost {
				t.Errorf("hostKey(%q) = %q, want %q", tc.url, got, tc.wantHost)
			}
			if got := logLabel(tc.url); got != tc.wantLabel {
				t.Errorf("logLabel(%q) = %q, want %q", tc.url, got, tc.wantLabel)
			}
		})
	}
}

func TestScrapeTargets_NoDedupPrintsRepeatedLeaves(t *testing.T) {
	leaf := certLeafNamesB64(t, "example.com")
	tests := []struct {
		name    string
		noDedup bool
		want    int
	}{
		{"dedup", false, 1},
		{"no dedup", true, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			targets := newSharedHostLogs(t, 1, 3, leaf, okStatus)
			opts := concurrencyOptions(t)
			opts.NoDedup = tt.noDedup
			if err := scrapeWith(t, context.Background(), opts, targets); err != nil {
				t.Fatal(err)
			}
			lines := readLinesSorted(t, opts.Output)
			if len(lines) != tt.want {
				t.Fatalf("got %d lines %v, want %d", len(lines), lines, tt.want)
			}
			for _, l := range lines {
				if l != "example.com" {
					t.Errorf("line = %q, want example.com", l)
				}
			}
		})
	}
}
