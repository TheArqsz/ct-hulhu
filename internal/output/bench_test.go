package output

import (
	"bufio"
	"fmt"
	"io"
	"testing"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

// BenchmarkWriteResultDedup writes 200k results in which every second one
// repeats the previous domain, so half of them are deduplicated.
func BenchmarkWriteResultDedup(b *testing.B) {
	const total = 200_000
	results := make([]ctlog.CertResult, total)
	for i := range results {
		r := &results[i]
		r.LogURL = "https://log.example.net/"
		if i%2 == 0 {
			r.Domains = []string{fmt.Sprintf("host%07d.example.net", i)}
			r.Index = int64(i)
		} else {
			r.Domains = results[i-1].Domains
			r.Index = results[i-1].Index
		}
	}
	const unique = total / 2

	cases := []struct {
		name     string
		jsonMode bool
		fields   string
	}{
		{"Domains", false, "domains"},
		{"JSON", true, ""},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := &Writer{
					bw:       bufio.NewWriter(io.Discard),
					seen:     make(map[string]struct{}),
					jsonMode: tc.jsonMode,
					fields:   tc.fields,
				}
				for i := range results {
					w.WriteResult(&results[i])
				}
				if got := w.Stats(); got != unique {
					b.Fatalf("wrote %d results, want %d", got, unique)
				}
			}
		})
	}
}
