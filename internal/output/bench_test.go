package output

import (
	"bufio"
	"fmt"
	"io"
	"testing"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

// BenchmarkWriteResultDedup writes 200k results. In the Domains case every
// second result repeats the previous domain, so half of the values are
// deduplicated. In the JSON case every entry is distinct, since the writer
// receives each entry once.
func BenchmarkWriteResultDedup(b *testing.B) {
	const total = 200_000
	repeated := make([]ctlog.CertResult, total)
	distinct := make([]ctlog.CertResult, total)
	for i := range repeated {
		r := &repeated[i]
		r.LogURL = "https://log.example.net/"
		if i%2 == 0 {
			r.Domains = []string{fmt.Sprintf("host%07d.example.net", i)}
			r.Index = int64(i)
		} else {
			r.Domains = repeated[i-1].Domains
			r.Index = repeated[i-1].Index
		}
		d := &distinct[i]
		d.LogURL = "https://log.example.net/"
		d.Domains = []string{fmt.Sprintf("host%07d.example.net", i)}
		d.Index = int64(i)
	}
	const unique = total / 2

	cases := []struct {
		name     string
		jsonMode bool
		fields   string
		dedup    bool
		results  []ctlog.CertResult
		want     int
	}{
		{"Domains", false, "domains", true, repeated, unique},
		{"JSON", true, "", false, distinct, total},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := &Writer{
					bw:       bufio.NewWriter(io.Discard),
					jsonMode: tc.jsonMode,
					fields:   tc.fields,
					dedup:    tc.dedup,
				}
				if tc.dedup {
					w.values = make(map[valueKey]struct{})
					w.dedupLimit = maxDedup
				}
				for i := range tc.results {
					w.WriteResult(&tc.results[i])
				}
				if got := w.Stats(); got != tc.want {
					b.Fatalf("wrote %d results, want %d", got, tc.want)
				}
			}
		})
	}
}
