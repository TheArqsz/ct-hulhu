package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestCalculateRange(t *testing.T) {
	tests := []struct {
		name      string
		opts      Options
		treeSize  int64
		wantStart int64
		wantEnd   int64
	}{
		{
			name:      "defaults fetch entire tree",
			opts:      Options{Start: -1},
			treeSize:  100000,
			wantStart: 0,
			wantEnd:   100000,
		},
		{
			name:      "count limits entries",
			opts:      Options{Start: -1, Count: 500},
			treeSize:  100000,
			wantStart: 0,
			wantEnd:   500,
		},
		{
			name:      "explicit start",
			opts:      Options{Start: 5000, Count: 1000},
			treeSize:  100000,
			wantStart: 5000,
			wantEnd:   6000,
		},
		{
			name:      "count clamped to tree size",
			opts:      Options{Start: -1, Count: 200000},
			treeSize:  100000,
			wantStart: 0,
			wantEnd:   100000,
		},
		{
			name:      "from-end with count",
			opts:      Options{Start: -1, FromEnd: true, Count: 5000},
			treeSize:  100000,
			wantStart: 95000,
			wantEnd:   100000,
		},
		{
			name:      "from-end count exceeds tree",
			opts:      Options{Start: -1, FromEnd: true, Count: 200000},
			treeSize:  100000,
			wantStart: 0,
			wantEnd:   100000,
		},
		{
			name:      "from-end default 10k",
			opts:      Options{Start: -1, FromEnd: true},
			treeSize:  100000,
			wantStart: 90000,
			wantEnd:   100000,
		},
		{
			name:      "from-end default clamped on small tree",
			opts:      Options{Start: -1, FromEnd: true},
			treeSize:  500,
			wantStart: 0,
			wantEnd:   500,
		},
		{
			name:      "from-end with explicit start",
			opts:      Options{Start: 80000, FromEnd: true},
			treeSize:  100000,
			wantStart: 80000,
			wantEnd:   100000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &Runner{opts: &tt.opts}
			start, end := r.calculateRange(tt.treeSize)
			if start != tt.wantStart || end != tt.wantEnd {
				t.Errorf("calculateRange(%d) = (%d, %d), want (%d, %d)",
					tt.treeSize, start, end, tt.wantStart, tt.wantEnd)
			}
		})
	}
}

func TestStateFilePath(t *testing.T) {
	r := &Runner{opts: &Options{StateDir: filepath.Join("tmp", "ct-hulhu")}}

	path := r.stateFilePath("https://ct.googleapis.com/logs/us1/argon2025h1/")
	want := filepath.Join("tmp", "ct-hulhu", "ct.googleapis.com_logs_us1_argon2025h1_.state.json")
	if path != want {
		t.Errorf("stateFilePath() = %q, want %q", path, want)
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		input  string
		maxLen int
		want   string
	}{
		{"short", 10, "short"},
		{"exactly10!", 10, "exactly10!"},
		{"this is way too long", 10, "this is .."},
		{"ab", 2, "ab"},
		{"abc", 1, "a"},
		{"abc", 0, ""},
		{"abc", 2, "ab"},
		{"zażółć", 7, "zaż.."},
		{"żółw", 1, ""},
	}

	for _, tt := range tests {
		got := truncate(tt.input, tt.maxLen)
		if got != tt.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tt.input, tt.maxLen, got, tt.want)
		}
	}
}

func TestReadLinesFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "domains.txt")
	content := "example.com\n# comment\n  sub.example.com  \n\nother.com\n"
	os.WriteFile(path, []byte(content), 0o644)

	lines, err := readLinesFromFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines, got %d: %v", len(lines), lines)
	}
	if lines[0] != "example.com" || lines[1] != "sub.example.com" || lines[2] != "other.com" {
		t.Errorf("unexpected lines: %v", lines)
	}
}

func TestReadLinesFromFile_NotFound(t *testing.T) {
	_, err := readLinesFromFile("/nonexistent/file.txt")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestLoadSaveProgress(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{opts: &Options{StateDir: dir}}
	logURL := "https://ct.example.com/log/"

	p := r.loadProgress(logURL)
	if p != nil {
		t.Fatal("expected nil progress initially")
	}

	r.saveProgress(logURL, 100000, 50000, 50001)

	p = r.loadProgress(logURL)
	if p == nil {
		t.Fatal("expected non-nil progress after save")
	}
	if p.LogURL != logURL {
		t.Errorf("LogURL = %q, want %q", p.LogURL, logURL)
	}
	if p.TreeSize != 100000 {
		t.Errorf("TreeSize = %d, want 100000", p.TreeSize)
	}
	if p.LastIndex != 50000 {
		t.Errorf("LastIndex = %d, want 50000", p.LastIndex)
	}
	if p.EntriesDone != 50001 {
		t.Errorf("EntriesDone = %d, want 50001", p.EntriesDone)
	}
}

func TestLoadProgress_CorruptFile(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{opts: &Options{StateDir: dir}}

	path := r.stateFilePath("https://ct.example.com/log/")
	os.WriteFile(path, []byte("not json"), 0o600)

	p := r.loadProgress("https://ct.example.com/log/")
	if p != nil {
		t.Error("expected nil for corrupt state file")
	}
}

func TestSaveProgress_CreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "state")
	r := &Runner{opts: &Options{StateDir: dir}}

	r.saveProgress("https://ct.example.com/", 1000, 500, 501)

	data, err := os.ReadFile(r.stateFilePath("https://ct.example.com/"))
	if err != nil {
		t.Fatalf("expected state file to exist: %v", err)
	}

	var progress ctlog.ScrapeProgress
	if err := json.Unmarshal(data, &progress); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if progress.LastIndex != 500 {
		t.Errorf("LastIndex = %d, want 500", progress.LastIndex)
	}
}

func TestCollectDomains_FromOptions(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"example.com", "other.com"}}}
	domains, err := r.collectDomains(strings.NewReader(""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(domains) != 2 {
		t.Fatalf("expected 2 domains, got %d", len(domains))
	}
}

func TestCollectDomains_FromFile(t *testing.T) {
	configureLogger(true, false, true)
	dir := t.TempDir()
	path := filepath.Join(dir, "domains.txt")
	os.WriteFile(path, []byte("file-domain.com\n"), 0o644)

	r := &Runner{opts: &Options{
		Domain:     stringSlice{"cli-domain.com"},
		DomainFile: path,
	}}
	domains, err := r.collectDomains(strings.NewReader(""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(domains) != 2 {
		t.Fatalf("expected 2 domains, got %d: %v", len(domains), domains)
	}
}

func TestCollectDomains_MissingFile(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{DomainFile: filepath.Join(t.TempDir(), "missing.txt")}}
	if _, err := r.collectDomains(strings.NewReader("")); err == nil {
		t.Fatal("expected error for unreadable domain file")
	}
}

func TestCollectDomains_EmptyFile(t *testing.T) {
	configureLogger(true, false, true)
	path := filepath.Join(t.TempDir(), "domains.txt")
	os.WriteFile(path, []byte("# only comments\n\n"), 0o644)

	r := &Runner{opts: &Options{DomainFile: path}}
	if _, err := r.collectDomains(strings.NewReader("")); err == nil {
		t.Fatal("expected error for domain file without domains")
	}
}

func TestCollectDomains_Stdin(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"-"}}}
	domains, err := r.collectDomains(strings.NewReader("a.com\n\n# skip\n  b.com  \n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(domains) != 2 || domains[0] != "a.com" || domains[1] != "b.com" {
		t.Errorf("unexpected domains: %v", domains)
	}
}

func TestCollectDomains_StdinMixed(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"cli.com", "-"}}}
	domains, err := r.collectDomains(strings.NewReader("piped.com\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(domains) != 2 || domains[0] != "cli.com" || domains[1] != "piped.com" {
		t.Errorf("unexpected domains: %v", domains)
	}
}

func TestCollectDomains_StdinEmpty(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"cli.com", "-"}}}
	if _, err := r.collectDomains(strings.NewReader("# none\n\n")); err == nil {
		t.Fatal("expected error when stdin yields no domains")
	}
}

func TestCollectDomains_StdinNotReadWithoutDash(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"cli.com"}}}
	domains, err := r.collectDomains(failingReader{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(domains) != 1 || domains[0] != "cli.com" {
		t.Errorf("unexpected domains: %v", domains)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("stdin must not be read") }

func TestStringSlice_Set(t *testing.T) {
	var s stringSlice
	s.Set("a.com, b.com, c.com")
	if len(s) != 3 {
		t.Fatalf("expected 3 values, got %d: %v", len(s), s)
	}
	if s[0] != "a.com" || s[1] != "b.com" || s[2] != "c.com" {
		t.Errorf("unexpected values: %v", s)
	}
}

func TestStringSlice_SetEmpty(t *testing.T) {
	var s stringSlice
	if err := s.Set(",, ,"); err == nil {
		t.Error("expected error for input without non-empty values")
	}
	if len(s) != 0 {
		t.Errorf("expected 0 values for empty input, got %d: %v", len(s), s)
	}
}

func TestPathValue_SetEmpty(t *testing.T) {
	var path string
	v := pathValue{&path}
	if err := v.Set("  "); err == nil {
		t.Error("expected error for blank path")
	}
	if path != "" {
		t.Errorf("expected path to stay empty, got %q", path)
	}
}

func TestPathValue_Set(t *testing.T) {
	var path string
	if err := (pathValue{&path}).Set("domains.txt"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if path != "domains.txt" {
		t.Errorf("path = %q, want %q", path, "domains.txt")
	}
}

func TestStringSlice_String(t *testing.T) {
	s := stringSlice{"a.com", "b.com"}
	if s.String() != "a.com,b.com" {
		t.Errorf("String() = %q", s.String())
	}
}

func TestGetVersion_StripsVPrefix(t *testing.T) {
	orig := version
	defer func() { version = orig }()

	version = "v1.2.3"
	got := getVersion()
	if got != "1.2.3" {
		t.Errorf("getVersion() with v-prefixed version = %q, want %q", got, "1.2.3")
	}

	version = "1.2.3"
	got = getVersion()
	if got != "1.2.3" {
		t.Errorf("getVersion() without v prefix = %q, want %q", got, "1.2.3")
	}

	version = ""
	got = getVersion()
	if got == "" {
		t.Error("getVersion() should never return empty string")
	}
}

func TestParseBatch_CountsParseFailures(t *testing.T) {
	writer, err := output.NewWriter(filepath.Join(t.TempDir(), "out.txt"), false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	batch := ctlog.EntryBatch{
		StartIndex: 0,
		Entries: []ctlog.RawEntry{
			{LeafInput: []byte("example.com")},
			{LeafInput: make([]byte, 12)},
		},
	}
	r := &Runner{}
	failed := r.parseBatch(batch, certparser.New([]string{"example.com"}), writer, "", make(chan struct{}, 2), nil)
	if failed != 1 {
		t.Errorf("parse failures = %d, want 1", failed)
	}
}

type fakeCTLog struct {
	srv    *httptest.Server
	mu     sync.Mutex
	starts []int64
}

func newFakeCTLog(t *testing.T, treeSize int64, respond func(start, end int64) int) *fakeCTLog {
	t.Helper()
	return newFakeLog(t, treeSize, "", respond)
}

func newFakeLog(t *testing.T, treeSize int64, leaf string, respond func(start, end int64) int) *fakeCTLog {
	t.Helper()
	f := &fakeCTLog{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ct/v1/get-sth" {
			fmt.Fprintf(w, `{"tree_size":%d}`, treeSize)
			return
		}
		var start, end int64
		fmt.Sscanf(r.URL.RawQuery, "start=%d&end=%d", &start, &end)
		f.mu.Lock()
		f.starts = append(f.starts, start)
		f.mu.Unlock()
		if status := respond(start, end); status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		entries := make([]string, 0, end-start+1)
		for i := start; i <= end; i++ {
			entries = append(entries, fmt.Sprintf(`{"leaf_input":%q,"extra_data":""}`, leaf))
		}
		fmt.Fprintf(w, `{"entries":[%s]}`, strings.Join(entries, ","))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCTLog) requestedStarts() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.starts...)
}

func scrapeFakeLog(t *testing.T, logURL, stateDir string) error {
	t.Helper()
	configureLogger(true, false, true)
	outPath := filepath.Join(t.TempDir(), "out.txt")
	opts := &Options{
		Start:     -1,
		Timeout:   5,
		Retries:   0,
		BatchSize: 10,
		Workers:   4,
		Resume:    true,
		StateDir:  stateDir,
		Output:    outPath,
	}
	writer, err := output.NewWriter(outPath, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(opts)
	_, err = r.scrapeLog(context.Background(), logTarget{url: logURL}, certparser.New(nil), writer)
	return err
}

func scrapeFakeTargets(t *testing.T, ctx context.Context, named bool, targets ...logTarget) error {
	t.Helper()
	configureLogger(true, false, true)
	outPath := filepath.Join(t.TempDir(), "out.txt")
	writer, err := output.NewWriter(outPath, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	opts := &Options{
		Start:     -1,
		Timeout:   5,
		Retries:   0,
		BatchSize: 10,
		Workers:   4,
		StateDir:  t.TempDir(),
		Output:    outPath,
	}
	if named {
		for _, target := range targets {
			opts.LogURL = append(opts.LogURL, target.url)
		}
	}
	return New(opts).scrapeTargets(ctx, targets, certparser.New(nil), writer)
}

func TestScrapeTargets_Outcome(t *testing.T) {
	const treeSize = 40
	ok := func(start, end int64) int { return http.StatusOK }
	fail := func(start, end int64) int { return http.StatusInternalServerError }
	failFirstBatch := func(start, end int64) int {
		if start == 10 {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}

	for _, named := range []bool{false, true} {
		kind := "auto-discovered"
		if named {
			kind = "named"
		}

		t.Run(kind+"/every get-entries fails", func(t *testing.T) {
			srv := newFakeCTLog(t, treeSize, fail)
			err := scrapeFakeTargets(t, context.Background(), named, logTarget{url: srv.srv.URL})
			if err == nil || !strings.Contains(err.Error(), "all 1 logs failed") {
				t.Errorf("scrapeTargets() = %v, want all 1 logs failed", err)
			}
		})

		t.Run(kind+"/tree size fails for every log", func(t *testing.T) {
			broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(broken.Close)
			err := scrapeFakeTargets(t, context.Background(), named, logTarget{url: broken.URL})
			if err == nil || !strings.Contains(err.Error(), "all 1 logs failed") {
				t.Errorf("scrapeTargets() = %v, want all 1 logs failed", err)
			}
		})

		t.Run(kind+"/one good and one failing log", func(t *testing.T) {
			good := newFakeCTLog(t, treeSize, ok)
			bad := newFakeCTLog(t, treeSize, fail)
			err := scrapeFakeTargets(t, context.Background(), named, logTarget{url: good.srv.URL}, logTarget{url: bad.srv.URL})
			if named {
				if err == nil || !strings.Contains(err.Error(), "incomplete: 1 of 2 logs failed") {
					t.Errorf("scrapeTargets() = %v, want incomplete: 1 of 2 logs failed", err)
				}
			} else if err != nil {
				t.Errorf("scrapeTargets() error: %v", err)
			}
		})

		t.Run(kind+"/all logs complete", func(t *testing.T) {
			a := newFakeCTLog(t, treeSize, ok)
			b := newFakeCTLog(t, treeSize, ok)
			if err := scrapeFakeTargets(t, context.Background(), named, logTarget{url: a.srv.URL}, logTarget{url: b.srv.URL}); err != nil {
				t.Errorf("scrapeTargets() error: %v", err)
			}
		})

		t.Run(kind+"/dropped entries", func(t *testing.T) {
			srv := newFakeCTLog(t, treeSize, failFirstBatch)
			err := scrapeFakeTargets(t, context.Background(), named, logTarget{url: srv.srv.URL})
			if named {
				if err == nil || !strings.Contains(err.Error(), "incomplete: 10 entries dropped") {
					t.Errorf("scrapeTargets() = %v, want incomplete: 10 entries dropped", err)
				}
			} else if err != nil {
				t.Errorf("scrapeTargets() error: %v", err)
			}
		})

		t.Run(kind+"/cancelled during the only log", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
				if end > 0 {
					cancel()
				}
				return http.StatusInternalServerError
			})
			err := scrapeFakeTargets(t, ctx, named, logTarget{url: srv.srv.URL})
			if err == nil || !strings.Contains(err.Error(), "interrupted before the scrape finished") {
				t.Errorf("scrapeTargets() = %v, want interrupted before the scrape finished", err)
			}
		})

		t.Run(kind+"/cancelled after entries were fetched", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
				if start >= 20 {
					cancel()
				}
				return http.StatusOK
			})
			err := scrapeFakeTargets(t, ctx, named, logTarget{url: srv.srv.URL})
			if err == nil || !strings.Contains(err.Error(), "interrupted before the scrape finished") {
				t.Errorf("scrapeTargets() = %v, want interrupted before the scrape finished", err)
			}
		})
	}
}

func TestScrapeTargets_SkippedNamedLogIsIncomplete(t *testing.T) {
	configureLogger(true, false, true)
	srv := newFakeCTLog(t, 40, func(start, end int64) int { return http.StatusOK })
	outPath := filepath.Join(t.TempDir(), "out.txt")
	writer, err := output.NewWriter(outPath, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(&Options{
		Start:     -1,
		Timeout:   5,
		BatchSize: 10,
		Workers:   4,
		StateDir:  t.TempDir(),
		Output:    outPath,
		LogURL:    []string{srv.srv.URL, "https://skipped.example/"},
	})
	err = r.scrapeTargets(context.Background(), []logTarget{{url: srv.srv.URL}}, certparser.New(nil), writer)
	if err == nil || !strings.Contains(err.Error(), "incomplete: 1 of 2 logs failed") {
		t.Errorf("scrapeTargets() = %v, want incomplete: 1 of 2 logs failed", err)
	}
}

func TestScrapeLog_SavesOnlyContiguousProgress(t *testing.T) {
	const treeSize = 40

	t.Run("all get-entries fail", func(t *testing.T) {
		srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
			return http.StatusInternalServerError
		})
		stateDir := t.TempDir()
		if err := scrapeFakeLog(t, srv.srv.URL, stateDir); err == nil {
			t.Error("scrapeLog() = nil, want error when no entries were fetched")
		}

		r := &Runner{opts: &Options{StateDir: stateDir}}
		if p := r.loadProgress(srv.srv.URL); p != nil {
			t.Errorf("state saved without any contiguous progress: %+v", *p)
		}
	})

	t.Run("middle batch fails", func(t *testing.T) {
		srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
			if start == 10 {
				return http.StatusInternalServerError
			}
			return http.StatusOK
		})
		stateDir := t.TempDir()
		if err := scrapeFakeLog(t, srv.srv.URL, stateDir); err != nil {
			t.Fatal(err)
		}

		r := &Runner{opts: &Options{StateDir: stateDir}}
		p := r.loadProgress(srv.srv.URL)
		if p == nil {
			t.Fatal("expected saved progress")
		}
		if p.LastIndex != 9 {
			t.Errorf("LastIndex = %d, want 9", p.LastIndex)
		}
		if p.EntriesDone != 10 {
			t.Errorf("EntriesDone = %d, want 10", p.EntriesDone)
		}
	})

	t.Run("batches served out of order", func(t *testing.T) {
		seen30 := make(chan struct{})
		var once sync.Once
		srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
			if start == 30 {
				once.Do(func() { close(seen30) })
				return http.StatusInternalServerError
			}
			if start == 10 {
				select {
				case <-seen30:
				case <-time.After(3 * time.Second):
				}
			}
			return http.StatusOK
		})
		stateDir := t.TempDir()
		if err := scrapeFakeLog(t, srv.srv.URL, stateDir); err != nil {
			t.Fatal(err)
		}

		r := &Runner{opts: &Options{StateDir: stateDir}}
		p := r.loadProgress(srv.srv.URL)
		if p == nil {
			t.Fatal("expected saved progress")
		}
		if p.LastIndex != 29 {
			t.Errorf("LastIndex = %d, want 29", p.LastIndex)
		}
		if p.EntriesDone != 30 {
			t.Errorf("EntriesDone = %d, want 30", p.EntriesDone)
		}
	})

	t.Run("saved last index equal to start resumes after it", func(t *testing.T) {
		srv := newFakeCTLog(t, treeSize, func(start, end int64) int {
			return http.StatusOK
		})
		stateDir := t.TempDir()
		seed := &Runner{opts: &Options{StateDir: stateDir}}
		seed.saveProgress(srv.srv.URL, treeSize, 0, 1)

		if err := scrapeFakeLog(t, srv.srv.URL, stateDir); err != nil {
			t.Fatal(err)
		}

		for _, start := range srv.requestedStarts() {
			if start == 0 {
				t.Fatal("entry 0 was fetched again despite saved LastIndex 0")
			}
		}
		r := &Runner{opts: &Options{StateDir: stateDir}}
		p := r.loadProgress(srv.srv.URL)
		if p == nil || p.LastIndex != treeSize-1 {
			t.Errorf("progress after resume = %+v, want LastIndex %d", p, treeSize-1)
		}
	})
}

func TestSaveProgress_FailureWarnsAndLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{opts: &Options{StateDir: dir}}
	logURL := "https://ct.example.com/log/"
	if err := os.Mkdir(r.stateFilePath(logURL), 0o700); err != nil {
		t.Fatal(err)
	}

	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = stderr
	configureLogger(false, false, true)
	t.Cleanup(func() {
		os.Stderr = origStderr
		configureLogger(true, false, true)
		_ = stderr.Close()
	})

	r.saveProgress(logURL, 100, 50, 51)

	os.Stderr = origStderr
	out, _ := os.ReadFile(stderr.Name())
	if !strings.Contains(string(out), "failed to write resume state") {
		t.Errorf("expected a warning about the failed save, got %q", out)
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("expected only the blocking directory in state dir, got %d entries", len(entries))
	}
}

func TestCollectDomains_Normalizes(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"Example.com.", "*.other.com", ".third.com"}}}
	domains, err := r.collectDomains(strings.NewReader(""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"example.com", "other.com", "third.com"}
	if !slices.Equal(domains, want) {
		t.Errorf("domains = %v, want %v", domains, want)
	}
}

func TestCollectDomains_RejectsEmptyAfterNormalization(t *testing.T) {
	configureLogger(true, false, true)
	r := &Runner{opts: &Options{Domain: stringSlice{"example.com", "*."}}}
	_, err := r.collectDomains(strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), `"*."`) {
		t.Fatalf("expected error naming the input, got %v", err)
	}
}

func setStderr(t *testing.T, f *os.File) {
	t.Helper()
	orig := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = orig })
}

func TestConfigureLoggerNoColorEnv(t *testing.T) {
	tty, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close() })
	setStderr(t, tty)

	t.Setenv("NO_COLOR", "1")
	configureLogger(false, false, false)
	if !log.noColor {
		t.Error("NO_COLOR set, want colour disabled")
	}

	t.Setenv("NO_COLOR", "")
	configureLogger(false, false, false)
	if log.noColor {
		t.Error("NO_COLOR empty, want colour enabled")
	}
}

func TestConfigureLoggerNoColorWhenStderrNotTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	setStderr(t, w)

	t.Setenv("NO_COLOR", "")
	configureLogger(false, false, false)
	if !log.noColor {
		t.Error("stderr is not a terminal, want colour disabled")
	}
}
