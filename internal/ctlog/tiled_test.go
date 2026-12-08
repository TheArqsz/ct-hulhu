package ctlog

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type testEntry struct {
	ts      uint64
	precert bool
	issuer  [32]byte
	signed  []byte
	preCert []byte
	ext     []byte
	chain   int
}

func appendU24(b, v []byte) []byte {
	n := len(v)
	b = append(b, byte(n>>16), byte(n>>8), byte(n))
	return append(b, v...)
}

func (e testEntry) leafBody() []byte {
	b := binary.BigEndian.AppendUint64(nil, e.ts)
	if e.precert {
		b = binary.BigEndian.AppendUint16(b, 1)
		b = append(b, e.issuer[:]...)
	} else {
		b = binary.BigEndian.AppendUint16(b, 0)
	}
	b = appendU24(b, e.signed)
	b = binary.BigEndian.AppendUint16(b, uint16(len(e.ext)))
	return append(b, e.ext...)
}

func (e testEntry) leaf() []byte {
	return append([]byte{0, 0}, e.leafBody()...)
}

func (e testEntry) extra() []byte {
	if !e.precert {
		return nil
	}
	return appendU24(nil, e.preCert)
}

func (e testEntry) tile() []byte {
	b := e.leafBody()
	if e.precert {
		b = appendU24(b, e.preCert)
	}
	b = binary.BigEndian.AppendUint16(b, uint16(32*e.chain))
	return append(b, make([]byte, 32*e.chain)...)
}

func testEntries(n int) []testEntry {
	entries := make([]testEntry, n)
	for i := range entries {
		entries[i] = testEntry{
			ts:     uint64(1700000000000 + i),
			signed: fmt.Appendf(nil, "signed-%d", i),
			ext:    []byte{0xAA, byte(i)},
			chain:  i % 3,
		}
		if i%3 == 0 {
			entries[i].precert = true
			entries[i].issuer[0] = byte(i)
			entries[i].preCert = fmt.Appendf(nil, "pre-%d", i)
		}
	}
	return entries
}

func tileOf(entries []testEntry) []byte {
	var b []byte
	for _, e := range entries {
		b = append(b, e.tile()...)
	}
	return b
}

func checkpointBody(size int64) string {
	return fmt.Sprintf("log.example.com/2027h1\n%d\nnpGtlIlLFZzd9uI8oEctL4qd67euWzMrwbnSDs7wKAU=\n\n— log.example.com/2027h1 sig\n", size)
}

type fakeLog struct {
	size     int64
	tiles    map[string][]byte
	gzipAll  bool
	mu       sync.Mutex
	paths    []string
	encoding []string
}

func (f *fakeLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.encoding = append(f.encoding, r.Header.Get("Accept-Encoding"))
	f.mu.Unlock()

	if r.URL.Path == "/checkpoint" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, checkpointBody(f.size))
		return
	}
	body, ok := f.tiles[strings.TrimPrefix(r.URL.Path, "/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if f.gzipAll {
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		zw.Write(body)
		zw.Close()
		return
	}
	w.Write(body)
}

func (f *fakeLog) tilePaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.paths {
		if p != "/checkpoint" {
			out = append(out, p)
		}
	}
	return out
}

func newFakeLog(t *testing.T, log *fakeLog) (*TiledSource, *fakeLog) {
	t.Helper()
	srv := httptest.NewServer(log)
	t.Cleanup(srv.Close)
	return NewTiledSource(srv.URL+"/", 5*time.Second, 0), log
}

func TestTilePath(t *testing.T) {
	tests := map[int64]string{
		0:       "000",
		999:     "999",
		1000:    "x001/000",
		1234067: "x001/x234/067",
		1000000: "x001/x000/000",
	}
	for n, want := range tests {
		if got := tilePath(n); got != want {
			t.Errorf("tilePath(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestTiledTreeSize(t *testing.T) {
	valid := "log.example.com/2027h1\n1234\nhash"
	tests := []struct {
		name    string
		body    string
		want    int64
		wantErr bool
	}{
		{name: "checkpoint", body: checkpointBody(1234), want: 1234},
		{name: "no trailing newline", body: valid, want: 1234},
		{name: "html page", body: "<html><body>not found</body></html>\n", wantErr: true},
		{name: "negative size", body: "log\n-5\nhash\n", wantErr: true},
		{name: "signed size", body: "log\n+5\nhash\n", wantErr: true},
		{name: "missing root hash", body: "log\n5\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()

			size, err := NewTiledSource(srv.URL, 5*time.Second, 0).TreeSize(context.Background())
			if tt.wantErr {
				if err == nil {
					t.Fatalf("TreeSize() = %d, want error", size)
				}
				return
			}
			if err != nil {
				t.Fatalf("TreeSize() error: %v", err)
			}
			if size != tt.want {
				t.Errorf("TreeSize() = %d, want %d", size, tt.want)
			}
		})
	}
}

func TestTiledEntries_FullTile(t *testing.T) {
	entries := testEntries(256)
	src, log := newFakeLog(t, &fakeLog{
		size:  512,
		tiles: map[string][]byte{"tile/data/000": tileOf(entries)},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 10, 12)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d entries, want 3", len(got))
	}
	for i, raw := range got {
		want := entries[10+i]
		if !bytes.Equal(raw.LeafInput, want.leaf()) {
			t.Errorf("entry %d LeafInput = %x, want %x", 10+i, raw.LeafInput, want.leaf())
		}
		if !bytes.Equal(raw.ExtraData, want.extra()) {
			t.Errorf("entry %d ExtraData = %x, want %x", 10+i, raw.ExtraData, want.extra())
		}
	}
	if paths := log.tilePaths(); !slices.Equal(paths, []string{"/tile/data/000"}) {
		t.Errorf("tile requests = %v, want one full tile", paths)
	}
}

func TestTiledEntries_StopsAtTileEnd(t *testing.T) {
	entries := testEntries(256)
	src, _ := newFakeLog(t, &fakeLog{
		size:  512,
		tiles: map[string][]byte{"tile/data/000": tileOf(entries), "tile/data/001": tileOf(entries)},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 250, 300)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 6 {
		t.Fatalf("got %d entries, want 6 (end of tile 0)", len(got))
	}
}

func TestTiledEntries_PartialTile(t *testing.T) {
	entries := testEntries(256)
	src, log := newFakeLog(t, &fakeLog{
		size: 600,
		tiles: map[string][]byte{
			"tile/data/000":      tileOf(entries),
			"tile/data/001":      tileOf(entries),
			"tile/data/002.p/88": tileOf(entries[:88]),
		},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 512, 515)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d entries, want 4", len(got))
	}
	if !bytes.Equal(got[0].LeafInput, entries[0].leaf()) {
		t.Errorf("first partial entry LeafInput mismatch")
	}

	if _, err := src.Entries(ctx, 256, 299); err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	want := []string{"/tile/data/002.p/88", "/tile/data/001"}
	if paths := log.tilePaths(); !slices.Equal(paths, want) {
		t.Errorf("tile requests = %v, want %v", paths, want)
	}
}

func TestTiledEntries_LastTileWithinKnownSize(t *testing.T) {
	entries := testEntries(256)
	src, log := newFakeLog(t, &fakeLog{
		size:  300,
		tiles: map[string][]byte{"tile/data/001.p/44": tileOf(entries[:44])},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 256, 299)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 44 {
		t.Fatalf("got %d entries, want 44", len(got))
	}
	if paths := log.tilePaths(); !slices.Equal(paths, []string{"/tile/data/001.p/44"}) {
		t.Errorf("tile requests = %v, want the partial tile only", paths)
	}
}

func TestTiledEntries_PartialFallsBackToFullTile(t *testing.T) {
	entries := testEntries(256)
	src, log := newFakeLog(t, &fakeLog{
		size:  300,
		tiles: map[string][]byte{"tile/data/001": tileOf(entries)},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 256, 260)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d entries, want 5", len(got))
	}
	if !bytes.Equal(got[4].LeafInput, entries[4].leaf()) {
		t.Errorf("entry 4 LeafInput mismatch after fallback")
	}
	want := []string{"/tile/data/001.p/44", "/tile/data/001"}
	if paths := log.tilePaths(); !slices.Equal(paths, want) {
		t.Errorf("tile requests = %v, want %v", paths, want)
	}
}

func TestTiledEntries_StartBeyondKnownSize(t *testing.T) {
	src, log := newFakeLog(t, &fakeLog{size: 300, tiles: map[string][]byte{}})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := src.Entries(ctx, 300, 310); err == nil {
		t.Fatal("Entries() beyond tree size returned no error")
	}
	if paths := log.tilePaths(); len(paths) != 0 {
		t.Errorf("tile requests = %v, want none", paths)
	}
}

func TestTiledEntries_RefreshesSizeForNewEntries(t *testing.T) {
	entries := testEntries(256)
	log := &fakeLog{size: 256, tiles: map[string][]byte{"tile/data/000": tileOf(entries)}}
	src, _ := newFakeLog(t, log)
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	log.mu.Lock()
	log.size = 258
	log.tiles["tile/data/001.p/2"] = tileOf(entries[:2])
	log.mu.Unlock()

	got, err := src.Entries(ctx, 256, 257)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2", len(got))
	}
}

func TestTiledEntries_GzipAndRequestEncoding(t *testing.T) {
	entries := testEntries(256)
	src, log := newFakeLog(t, &fakeLog{
		size:    256,
		gzipAll: true,
		tiles:   map[string][]byte{"tile/data/000": tileOf(entries)},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	got, err := src.Entries(ctx, 0, 255)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(got) != 256 {
		t.Fatalf("got %d entries, want 256", len(got))
	}
	if !bytes.Equal(got[1].LeafInput, entries[1].leaf()) {
		t.Errorf("entry 1 LeafInput mismatch after gzip")
	}
	for _, enc := range log.encoding {
		if !strings.Contains(enc, "gzip") {
			t.Errorf("Accept-Encoding = %q, want gzip offered by the client", enc)
		}
	}
}

func TestTiledEntries_MalformedTile(t *testing.T) {
	entries := testEntries(2)
	full := tileOf(entries)
	tests := []struct {
		name string
		body []byte
		want string
	}{
		{name: "truncated entry", body: full[:len(full)-5], want: "truncated"},
		{name: "too few entries", body: tileOf(entries[:1]), want: "want 2"},
		{name: "trailing bytes", body: append(tileOf(entries), 0x00), want: "trailing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, _ := newFakeLog(t, &fakeLog{
				size:  258,
				tiles: map[string][]byte{"tile/data/001.p/2": tt.body},
			})
			ctx := context.Background()
			if _, err := src.TreeSize(ctx); err != nil {
				t.Fatal(err)
			}
			_, err := src.Entries(ctx, 256, 257)
			if err == nil {
				t.Fatal("Entries() returned no error for malformed tile")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestTiledEntries_ConcurrentUse(t *testing.T) {
	entries := testEntries(256)
	src, _ := newFakeLog(t, &fakeLog{
		size: 600,
		tiles: map[string][]byte{
			"tile/data/000":      tileOf(entries),
			"tile/data/001":      tileOf(entries),
			"tile/data/002.p/88": tileOf(entries[:88]),
		},
	})
	ctx := context.Background()
	if _, err := src.TreeSize(ctx); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := src.Entries(ctx, int64(i*25), int64(i*25+24)); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := src.TreeSize(ctx); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func FuzzParseDataTile(f *testing.F) {
	entries := testEntries(4)
	f.Add(tileOf(entries[:1]), uint8(1))
	f.Add(tileOf(entries), uint8(4))
	f.Add(append(tileOf(entries), 0x00), uint8(4))
	f.Add(tileOf(entries[:2]), uint8(3))
	f.Fuzz(func(t *testing.T, body []byte, width uint8) {
		got, err := parseDataTile(body, int64(width))
		if err == nil && len(got) != int(width) {
			t.Fatalf("got %d entries, want %d", len(got), width)
		}
	})
}

func FuzzParseCheckpointSize(f *testing.F) {
	f.Add([]byte(checkpointBody(0)))
	f.Add([]byte(checkpointBody(1 << 40)))
	f.Add([]byte("log.example.com/2027h1\n12\n"))
	f.Fuzz(func(t *testing.T, body []byte) {
		size, err := parseCheckpointSize(body)
		if err == nil && size < 0 {
			t.Fatalf("size = %d, want >= 0", size)
		}
	})
}
