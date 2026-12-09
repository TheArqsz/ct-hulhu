package ctlog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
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

// benchBackoffUnit shrinks the 1 s retry backoff so retry waits fit a benchmark.
// Request latency and the pool's 500 ms tick keep their real values.
const benchBackoffUnit = 50 * time.Millisecond

// tokenBucket answers 429 once a server-side request budget is spent.
type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func (t *tokenBucket) allow(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last.IsZero() {
		t.tokens = t.burst
	} else {
		t.tokens = min(t.burst, t.tokens+now.Sub(t.last).Seconds()*t.rate)
	}
	t.last = now
	if t.tokens < 1 {
		return false
	}
	t.tokens--
	return true
}

func dropConn(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			conn.Close()
		}
	}
}

// BenchmarkFetchRange measures one pool fetch per op against an RFC 6962 server
// with a 50 ms round trip and the client's default retries (3). Each op reports
// requests, failed responses, delivered and dropped entries.
func BenchmarkFetchRange(b *testing.B) {
	const (
		latency  = 50 * time.Millisecond
		pageSize = 256
		workers  = 4
	)
	cases := []struct {
		name         string
		entries      int64
		clean        bool   // every entry must be delivered
		inflight     int32  // 429 when more requests are in flight (0 = off)
		retryAfter   string // Retry-After header on 429/503, empty to omit
		rate         float64
		flakyEvery   int64         // every Nth request answers 500 (0 = off)
		dead         bool          // every request answers 503
		outage       time.Duration // requests fail for this long after the op's first request
		outageStatus int           // status answered during the outage, 0 drops the connection
	}{
		{name: "Delta1k", entries: 1_000, clean: true},
		{name: "Delta16k", entries: 16_384, clean: true},
		{name: "Catchup100k", entries: 100_000, clean: true},
		{name: "InFlightCap2", entries: 16_384, inflight: 2},
		{name: "InFlightCap2RetryAfter0", entries: 16_384, inflight: 2, retryAfter: "0"},
		{name: "RateLimited20", entries: 16_384, rate: 20},
		{name: "Flaky10pct", entries: 16_384, flakyEvery: 10},
		{name: "Dead", entries: 1_000, dead: true},
		// Outage durations are real seconds (3, 8, 20, 60) scaled by benchBackoffUnit.
		{name: "Outage3s503", entries: 4_096, outage: 3 * benchBackoffUnit, outageStatus: 503},
		{name: "Outage8s503", entries: 4_096, outage: 8 * benchBackoffUnit, outageStatus: 503},
		{name: "Outage20s503", entries: 4_096, outage: 20 * benchBackoffUnit, outageStatus: 503},
		{name: "Outage8s500", entries: 4_096, outage: 8 * benchBackoffUnit, outageStatus: 500},
		{name: "Outage8sDrop", entries: 4_096, outage: 8 * benchBackoffUnit},
		{name: "Dead100k", entries: 100_000, dead: true},
		{name: "Outage60s503", entries: 4_096, outage: 60 * benchBackoffUnit, outageStatus: 503},
	}
	leaf := bytes.Repeat([]byte{0x30}, 64)
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			saved := backoffUnit
			backoffUnit = benchBackoffUnit
			b.Cleanup(func() { backoffUnit = saved })

			var requests, failed atomic.Int64
			var outageStart atomic.Int64
			var inflightNow atomic.Int32
			bucket := &tokenBucket{rate: tc.rate, burst: workers}
			reject := func(w http.ResponseWriter, code int) {
				failed.Add(1)
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				http.Error(w, http.StatusText(code), code)
			}
			srv := benchServer(b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seq := requests.Add(1)
				if tc.outage > 0 {
					outageStart.CompareAndSwap(0, time.Now().UnixNano())
					if time.Now().UnixNano() < outageStart.Load()+int64(tc.outage) {
						if tc.outageStatus == 0 {
							failed.Add(1)
							dropConn(w)
						} else {
							reject(w, tc.outageStatus)
						}
						return
					}
				}
				if tc.dead {
					reject(w, http.StatusServiceUnavailable)
					return
				}
				if tc.inflight > 0 {
					if inflightNow.Add(1) > tc.inflight {
						inflightNow.Add(-1)
						reject(w, http.StatusTooManyRequests)
						return
					}
					defer inflightNow.Add(-1)
				}
				if tc.rate > 0 && !bucket.allow(time.Now()) {
					reject(w, http.StatusTooManyRequests)
					return
				}
				if tc.flakyEvery > 0 && seq%tc.flakyEvery == 0 {
					reject(w, http.StatusInternalServerError)
					return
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
			client := NewClient(srv.URL, 30*time.Second, 3)

			b.ReportAllocs()
			var delivered, dropped int64
			for b.Loop() {
				outageStart.Store(0)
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
				if tc.clean && n != tc.entries {
					b.Fatalf("delivered %d entries, want %d", n, tc.entries)
				}
				delivered += n
				dropped += pool.DroppedEntries()
			}
			ops := float64(b.N)
			b.ReportMetric(float64(requests.Load())/ops, "requests/op")
			b.ReportMetric(float64(failed.Load())/ops, "errors/op")
			b.ReportMetric(float64(requests.Load()-failed.Load())/ops, "successes/op")
			b.ReportMetric(float64(delivered)/(float64(tc.entries)*ops), "delivered/op")
			b.ReportMetric(float64(dropped)/ops, "dropped/op")
		})
	}
}
