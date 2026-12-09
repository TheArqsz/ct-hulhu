package runner

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
	"github.com/TheArqsz/ct-hulhu/internal/output"
)

const benchRTT = 5 * time.Millisecond

// benchFragments returns JSON get-entries items for 1024 distinct x509 leaves.
// Logs serve them cyclically, so writer dedup sees repeats.
func benchFragments(b testing.TB) [][]byte {
	b.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	frags := make([][]byte, 1024)
	for i := range frags {
		host := fmt.Sprintf("host%04d.example.net", i)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(int64(i + 1)),
			Subject:      pkix.Name{CommonName: host},
			NotBefore:    time.Unix(1700000000, 0),
			NotAfter:     time.Unix(1800000000, 0),
			DNSNames:     []string{host, "www." + host, "api." + host},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			b.Fatal(err)
		}
		leaf := binary.BigEndian.AppendUint64([]byte{0, 0}, 1700000000000)
		leaf = binary.BigEndian.AppendUint16(leaf, 0)
		leaf = append(leaf, byte(len(der)>>16), byte(len(der)>>8), byte(len(der)))
		leaf = append(leaf, der...)
		frags[i], err = json.Marshal(ctlog.RawEntry{LeafInput: leaf, ExtraData: []byte{}})
		if err != nil {
			b.Fatal(err)
		}
	}
	return frags
}

type benchLog struct {
	url      string
	frags    [][]byte
	treeSize int64
	pageCap  int64
	served   atomic.Int64
	requests atomic.Int64
}

// newBenchLog serves an httptest RFC 6962 log. pageCap limits entries per
// response; 0 means no limit.
func newBenchLog(b testing.TB, frags [][]byte, treeSize, pageCap int64) *benchLog {
	b.Helper()
	l := &benchLog{frags: frags, treeSize: treeSize, pageCap: pageCap}
	srv := httptest.NewServer(l)
	b.Cleanup(srv.Close)
	l.url = srv.URL
	return l
}

func (l *benchLog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ct/v1/get-sth" {
		fmt.Fprintf(w, `{"tree_size":%d}`, l.treeSize)
		return
	}
	q := r.URL.Query()
	start, err1 := strconv.ParseInt(q.Get("start"), 10, 64)
	end, err2 := strconv.ParseInt(q.Get("end"), 10, 64)
	if err1 != nil || err2 != nil {
		http.Error(w, "start and end must be integers", http.StatusBadRequest)
		return
	}
	end = min(end, l.treeSize-1)
	if l.pageCap > 0 {
		end = min(end, start+l.pageCap-1)
	}
	time.Sleep(benchRTT)

	var buf bytes.Buffer
	buf.WriteString(`{"entries":[`)
	for i := start; i <= end; i++ {
		if i > start {
			buf.WriteByte(',')
		}
		buf.Write(l.frags[i%int64(len(l.frags))])
	}
	buf.WriteString("]}")
	l.served.Add(end - start + 1)
	l.requests.Add(1)
	w.Write(buf.Bytes())
}

// newBenchTargets serves n logs. With sharedHost they are paths on one server,
// so they have the same url.Host.
func newBenchTargets(b testing.TB, frags [][]byte, n int, treeSize, pageCap int64, sharedHost bool) ([]logTarget, []*benchLog) {
	b.Helper()
	targets := make([]logTarget, n)
	logs := make([]*benchLog, n)
	if !sharedHost {
		for i := range logs {
			logs[i] = newBenchLog(b, frags, treeSize, pageCap)
			targets[i] = logTarget{url: logs[i].url}
		}
		return targets, logs
	}

	mux := http.NewServeMux()
	for i := range logs {
		logs[i] = &benchLog{frags: frags, treeSize: treeSize, pageCap: pageCap}
		prefix := "/log" + strconv.Itoa(i)
		mux.Handle(prefix+"/", http.StripPrefix(prefix, logs[i]))
	}
	srv := httptest.NewServer(mux)
	b.Cleanup(srv.Close)
	for i := range targets {
		targets[i] = logTarget{url: srv.URL + "/log" + strconv.Itoa(i)}
		logs[i].url = targets[i].url
	}
	return targets, logs
}

func openDevNull(b testing.TB) *os.File {
	b.Helper()
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { f.Close() })
	return f
}

// newBenchWriter swaps os.Stdout because NewWriter captures it when built.
func newBenchWriter(b testing.TB, devNull *os.File) *output.Writer {
	b.Helper()
	stdout := os.Stdout
	os.Stdout = devNull
	defer func() { os.Stdout = stdout }()
	w, err := output.NewWriter("", false, "domains", false, true)
	if err != nil {
		b.Fatal(err)
	}
	return w
}

func benchRunner(b testing.TB) *Runner {
	return New(&Options{Start: -1, Timeout: 30, BatchSize: 256, Workers: 4, StateDir: b.TempDir()})
}

func BenchmarkScrape(b *testing.B) {
	frags := benchFragments(b)
	cases := []struct {
		name       string
		logs       int
		entries    int64
		pageCap    int64
		sharedHost bool
	}{
		{"OneLog100k", 1, 100_000, 0, false},
		{"FourLogs25k", 4, 25_000, 0, false},
		{"EightLogs12k", 8, 12_500, 0, false},
		{"SharedHost4x25k", 4, 25_000, 0, true},
		{"ShortPages32", 1, 25_000, 32, false},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			configureLogger(true, false, true)
			devNull := openDevNull(b)
			targets, logs := newBenchTargets(b, frags, tc.logs, tc.entries, tc.pageCap, tc.sharedHost)
			r := benchRunner(b)
			parser := certparser.New(nil)
			want := int64(tc.logs) * tc.entries

			b.ReportAllocs()
			for b.Loop() {
				writer := newBenchWriter(b, devNull)
				if err := r.scrapeTargets(b.Context(), targets, parser, writer); err != nil {
					b.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					b.Fatal(err)
				}
			}

			var served, requests int64
			for _, l := range logs {
				served += l.served.Load()
				requests += l.requests.Load()
			}
			if served != int64(b.N)*want {
				b.Fatalf("served %d entries, want %d", served, int64(b.N)*want)
			}
			b.ReportMetric(float64(requests)/float64(b.N), "requests/op")
		})
	}
}

func BenchmarkMonitorCatchUp(b *testing.B) {
	configureLogger(true, false, true)
	const treeSize = 300_000
	frags := benchFragments(b)
	log := newBenchLog(b, frags, treeSize, 0)
	devNull := openDevNull(b)
	target := logTarget{url: log.url}
	r := benchRunner(b)
	parser := certparser.New(nil)

	b.ReportAllocs()
	for b.Loop() {
		writer := newBenchWriter(b, devNull)
		src := r.newSource(target)
		p := monitorPos{}
		for {
			var again bool
			p, again = r.pollLog(b.Context(), src, target, p, false, parser, writer)
			if !again {
				break
			}
		}
		if err := writer.Close(); err != nil {
			b.Fatal(err)
		}
		if p.pos != treeSize {
			b.Fatalf("caught up to %d, want %d", p.pos, treeSize)
		}
	}
	if got := log.served.Load(); got != int64(b.N)*treeSize {
		b.Fatalf("served %d entries, want %d", got, int64(b.N)*treeSize)
	}
}
