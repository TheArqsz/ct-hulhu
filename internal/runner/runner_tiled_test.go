package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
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

func TestScrapeLog_TiledTargetReadsTiles(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/checkpoint":
			w.Write([]byte("log.example.com/2027h1\n5\nhash\n\n"))
		default:
			const minimalLeaf = 8 + 2 + 3 + 2 + 2
			w.Write(make([]byte, 5*minimalLeaf))
		}
	}))
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "out.txt")
	writer, err := output.NewWriter(outPath, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	opts := &Options{Start: -1, Timeout: 5, BatchSize: 10, Workers: 1, StateDir: t.TempDir(), Output: outPath}
	r := New(opts)
	if _, err := r.scrapeLog(context.Background(), logTarget{url: srv.URL + "/", tiled: true}, certparser.New(nil), writer); err != nil {
		t.Fatalf("scrapeLog() error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(paths, "/tile/data/000.p/5") {
		t.Errorf("requests = %v, want the partial data tile", paths)
	}
	for _, p := range paths {
		if p != "/checkpoint" && p != "/tile/data/000.p/5" {
			t.Errorf("unexpected request %q for a tiled log", p)
		}
	}
}

func TestTiledTargetBatchSize(t *testing.T) {
	r := New(&Options{BatchSize: 32, Retries: 2, Timeout: 5})
	if _, ok := r.newSource(logTarget{url: "https://ct.example.com/", tiled: true}).(*ctlog.TiledSource); !ok {
		t.Error("tiled target did not create a TiledSource")
	}
	if _, ok := r.newSource(logTarget{url: "https://ct.example.com/"}).(*ctlog.Client); !ok {
		t.Error("RFC 6962 target did not create a Client")
	}
	if got := r.batchSize(logTarget{tiled: true}); got != ctlog.TileWidth {
		t.Errorf("tiled batch size = %d, want %d", got, ctlog.TileWidth)
	}
	if got := r.batchSize(logTarget{}); got != 32 {
		t.Errorf("RFC 6962 batch size = %d, want 32", got)
	}
}

func TestProbeLog(t *testing.T) {
	tests := []struct {
		name       string
		checkpoint int
		sth        int
		flaky      bool
		wantTiled  bool
		wantErr    bool
	}{
		{name: "static log", checkpoint: http.StatusOK, sth: http.StatusNotFound, wantTiled: true},
		{name: "rfc 6962 log", checkpoint: http.StatusNotFound, sth: http.StatusOK},
		{name: "neither", checkpoint: http.StatusNotFound, sth: http.StatusNotFound, wantErr: true},
		{name: "server errors", checkpoint: http.StatusInternalServerError, sth: http.StatusBadGateway, wantErr: true},
		{name: "transient checkpoint error", checkpoint: http.StatusOK, sth: http.StatusNotFound, flaky: true, wantTiled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			checkpoints := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/checkpoint":
					mu.Lock()
					checkpoints++
					first := checkpoints == 1
					mu.Unlock()
					if tt.flaky && first {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					if tt.checkpoint != http.StatusOK {
						w.WriteHeader(tt.checkpoint)
						return
					}
					w.Write([]byte("log.example.com/2027h1\n7\nhash\n\n"))
				case "/ct/v1/get-sth":
					if tt.sth != http.StatusOK {
						w.WriteHeader(tt.sth)
						return
					}
					w.Write([]byte(`{"tree_size":7}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			r := New(&Options{Timeout: 5, Retries: 1})
			target, err := r.probeLog(context.Background(), srv.URL+"/")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("probeLog() = %+v, want error", target)
				}
				if !strings.Contains(err.Error(), "monitoring URL") {
					t.Errorf("error = %v, want a hint to pass the monitoring URL", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("probeLog() error: %v", err)
			}
			if target.tiled != tt.wantTiled || target.url != srv.URL+"/" {
				t.Errorf("target = %+v, want tiled=%v", target, tt.wantTiled)
			}
		})
	}
}

func TestDownloadsWholeLogs(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want bool
	}{
		{name: "no bounds", opts: Options{Start: -1}, want: true},
		{name: "count set", opts: Options{Start: -1, Count: 10}, want: false},
		{name: "from end", opts: Options{Start: -1, FromEnd: true}, want: false},
		{name: "explicit start zero", opts: Options{Start: 0}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := tt.opts
			if got := New(&opts).downloadsWholeLogs(); got != tt.want {
				t.Errorf("downloadsWholeLogs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveLogTargetsSkipsFailedProbe(t *testing.T) {
	r := New(&Options{Timeout: 1, Retries: 0, LogURL: []string{"https://127.0.0.1:1/"}})
	targets, err := r.resolveLogTargets(context.Background())
	if err != nil {
		t.Fatalf("resolveLogTargets() error: %v", err)
	}
	if len(targets) != 0 {
		t.Errorf("targets = %+v, want the failed log skipped", targets)
	}
}

func TestProbeLogForbiddenCheckpointIsNotRetried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checkpoint":
			w.WriteHeader(http.StatusForbidden)
		case "/ct/v1/get-sth":
			w.Write([]byte(`{"tree_size":7}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	r := New(&Options{Timeout: 5, Retries: 3})
	start := time.Now()
	target, err := r.probeLog(context.Background(), srv.URL+"/")
	if err != nil {
		t.Fatalf("probeLog() error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("probe took %v, want no retry backoff before get-sth", elapsed)
	}
	if target.tiled {
		t.Errorf("target = %+v, want RFC 6962", target)
	}
}
