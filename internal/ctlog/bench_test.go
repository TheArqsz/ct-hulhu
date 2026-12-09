package ctlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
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

// BenchmarkFetchRange measures one pool fetch per op against an RFC 6962 server
// with a 50 ms round trip, the latency where ramp-up matters.
func BenchmarkFetchRange(b *testing.B) {
	const (
		latency   = 50 * time.Millisecond
		pageSize  = 256
		workers   = 4
		throttled = 2
	)
	cases := []struct {
		name       string
		entries    int64
		throttled  bool
		retryAfter string
	}{
		{"Delta1k", 1_000, false, ""},
		{"Delta16k", 16_384, false, ""},
		{"Catchup100k", 100_000, false, ""},
		{"Throttled", 16_384, true, "0"},
		{"ThrottledRetryAfter1", 1_000, true, "1"},
	}
	leaf := bytes.Repeat([]byte{0x30}, 64)
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			var requests, rejected atomic.Int64
			var inflight atomic.Int32
			srv := benchServer(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if tc.throttled {
					if inflight.Add(1) > throttled {
						inflight.Add(-1)
						rejected.Add(1)
						w.Header().Set("Retry-After", tc.retryAfter)
						http.Error(w, "too many requests", http.StatusTooManyRequests)
						return
					}
					defer inflight.Add(-1)
				}
				q := r.URL.Query()
				start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
				end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
				n := min(end-start+1, pageSize, tc.entries-start)
				select {
				case <-time.After(latency):
				case <-r.Context().Done():
					return
				}
				resp := GetEntriesResponse{Entries: make([]RawEntry, n)}
				for i := range resp.Entries {
					resp.Entries[i] = RawEntry{LeafInput: leaf}
				}
				json.NewEncoder(w).Encode(resp)
			}))
			client := NewClient(srv.URL, 30*time.Second, 0)

			b.ReportAllocs()
			var delivered, dropped int64
			for b.Loop() {
				pool := NewWorkerPool(client, pageSize, workers)
				results := make(chan EntryBatch)
				got := make(chan int64)
				go func() {
					var n int64
					for batch := range results {
						n += int64(len(batch.Entries))
					}
					got <- n
				}()
				if err := pool.FetchRange(b.Context(), 0, tc.entries, results); err != nil {
					b.Fatal(err)
				}
				n := <-got
				if !tc.throttled && n != tc.entries {
					b.Fatalf("delivered %d entries, want %d", n, tc.entries)
				}
				delivered += n
				dropped += pool.DroppedEntries()
			}
			ops := float64(b.N)
			b.ReportMetric(float64(requests.Load())/ops, "requests/op")
			b.ReportMetric(float64(rejected.Load())/ops, "errors/op")
			b.ReportMetric(float64(requests.Load()-rejected.Load())/ops, "successes/op")
			b.ReportMetric(float64(delivered)/(float64(tc.entries)*ops), "delivered/op")
			b.ReportMetric(float64(dropped)/ops, "dropped/op")
		})
	}
}
