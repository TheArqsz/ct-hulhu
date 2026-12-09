package certparser

import (
	"bytes"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"testing"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

// benchEntries returns 1000 leaves: 60% x509 and 40% precert, each with three
// SANs. Every 100th leaf also carries the one filter domain that matches.
// Chains and SCT payloads are sized like real logs (~3 KB of extra_data).
func benchEntries(b *testing.B) []ctlog.RawEntry {
	b.Helper()
	intermediate := makeTestCert(b, "Benchmark Intermediate CA", nil, nil, nil)
	var chain []byte
	for range 6 {
		chain = appendUint24(chain, len(intermediate))
		chain = append(chain, intermediate...)
	}
	sct := pkix.Extension{
		Id:    asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 4, 2},
		Value: bytes.Repeat([]byte{0xAB}, 1000),
	}

	entries := make([]ctlog.RawEntry, 1000)
	for i := range entries {
		host := fmt.Sprintf("host%04d.example.net", i)
		names := []string{host, "www." + host, "api." + host}
		if i%100 == 7 {
			names = append(names, "target.example.org")
		}
		if i%5 < 3 {
			der := makeTestCert(b, host, names, nil, nil, sct)
			entries[i] = ctlog.RawEntry{LeafInput: makeX509Leaf(b, der), ExtraData: chain}
			continue
		}
		der := makeTestCert(b, host, names, nil, nil, poisonExtension)
		leaf, extra := makePrecertLeaf(b, der)
		entries[i] = ctlog.RawEntry{LeafInput: leaf, ExtraData: extra}
	}
	return entries
}

// benchFilter returns the matching domain and n-1 domains that never occur in the
// leaves. Above maxPrefilterFilters the raw-bytes prefilter is skipped.
func benchFilter(n int) []string {
	filter := []string{"target.example.org"}
	for i := range n - 1 {
		filter = append(filter, fmt.Sprintf("nomatch-%d.invalid", i))
	}
	return filter
}

func BenchmarkParseEntry(b *testing.B) {
	entries := benchEntries(b)
	const logURL = "https://log.example.net/"
	cases := []struct {
		name    string
		domains []string
		matches int
	}{
		{"NoFilter", nil, 1000},
		{"OneDomain", benchFilter(1), 10},
		{"Domains50", benchFilter(50), 10},
		{"Domains500", benchFilter(500), 10},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			p := New(tc.domains)

			matches := 0
			for i, e := range entries {
				res, err := p.ParseEntry(e, int64(i), logURL)
				if err != nil {
					b.Fatalf("entry %d: %v", i, err)
				}
				if res != nil {
					matches++
				}
			}
			if matches != tc.matches {
				b.Fatalf("got %d matches, want %d", matches, tc.matches)
			}

			b.ReportAllocs()
			for b.Loop() {
				for i, e := range entries {
					p.ParseEntry(e, int64(i), logURL)
				}
			}
		})
	}
}
