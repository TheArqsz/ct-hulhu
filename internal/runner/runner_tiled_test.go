package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"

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
			w.Write(nil)
		}
	}))
	defer srv.Close()

	outPath := filepath.Join(t.TempDir(), "out.txt")
	writer, err := output.NewWriter(outPath, false, "domains", false)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	opts := &Options{Start: -1, Timeout: 5, BatchSize: 10, Workers: 1, StateDir: t.TempDir(), Output: outPath}
	r := New(opts)
	if err := r.scrapeLog(context.Background(), logTarget{url: srv.URL + "/", tiled: true}, certparser.New(nil), writer); err != nil {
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
