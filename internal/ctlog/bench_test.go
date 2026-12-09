package ctlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func benchServer(b *testing.B, h http.Handler) *httptest.Server {
	srv := httptest.NewServer(h)
	b.Cleanup(srv.Close)
	return srv
}

func benchBatchBody(b *testing.B, leaf, extra []byte, n int) []byte {
	resp := GetEntriesResponse{Entries: make([]RawEntry, n)}
	for i := range resp.Entries {
		resp.Entries[i] = RawEntry{LeafInput: leaf, ExtraData: extra}
	}
	body, err := json.Marshal(resp)
	if err != nil {
		b.Fatal(err)
	}
	return body
}

func BenchmarkClientEntries(b *testing.B) {
	x509Leaf := bytes.Repeat([]byte{0x30}, 1500)
	copy(x509Leaf[10:12], []byte{0, 0}) // x509_entry
	precertLeaf := bytes.Clone(x509Leaf)
	precertLeaf[11] = 1 // precert_entry
	cases := []struct {
		name  string
		leaf  []byte
		extra []byte
	}{
		{"Chain3K", x509Leaf, bytes.Repeat([]byte{0x31}, 3000)},
		{"NoChain", x509Leaf, []byte{}},
		{"PrecertChain", precertLeaf, bytes.Repeat([]byte{0x31}, 3000)},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			body := benchBatchBody(b, tc.leaf, tc.extra, 256)
			srv := benchServer(b, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Write(body)
			}))
			client := NewClient(srv.URL, 30*time.Second, 0)

			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				entries, err := client.Entries(b.Context(), 0, 255)
				if err != nil || len(entries) != 256 {
					b.Fatalf("Entries() = %d entries, %v", len(entries), err)
				}
			}
		})
	}
}

// benchTileEntries sizes payloads like real logs: ~1.5 KB leaves, ~3 KB chains.
func benchTileEntries(n int) []testEntry {
	entries := testEntries(n)
	for i := range entries {
		entries[i].signed = bytes.Repeat([]byte{byte(i)}, 1500)
		entries[i].chain = 100
		if entries[i].precert {
			entries[i].preCert = bytes.Repeat([]byte{byte(i)}, 1000)
		}
	}
	return entries
}

func BenchmarkTiledEntries(b *testing.B) {
	cases := []struct {
		name  string
		width int64
	}{
		{"FullTile", TileWidth},
		{"PartialTile", 100},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			body := tileOf(benchTileEntries(int(tc.width)))
			tilePath := "tile/data/000"
			if tc.width < TileWidth {
				tilePath += fmt.Sprintf(".p/%d", tc.width)
			}
			srv := benchServer(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := strings.TrimPrefix(r.URL.Path, "/"); path {
				case "checkpoint":
					fmt.Fprint(w, checkpointBody(tc.width))
				case tilePath:
					w.Write(body)
				default:
					http.NotFound(w, r)
				}
			}))
			src := NewTiledSource(srv.URL+"/", 30*time.Second, 0)
			if _, err := src.TreeSize(b.Context()); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				entries, err := src.Entries(b.Context(), 0, tc.width-1)
				if err != nil || int64(len(entries)) != tc.width {
					b.Fatalf("Entries() = %d entries, %v", len(entries), err)
				}
			}
		})
	}
}
