package certparser

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

func TestMatchesDomain(t *testing.T) {
	tests := []struct {
		domain string
		filter string
		want   bool
	}{
		{"example.com", "example.com", true},

		{"sub.example.com", "example.com", true},
		{"deep.sub.example.com", "example.com", true},
		{"notexample.com", "example.com", false},

		{"*.example.com", "example.com", true},
		{"*.sub.example.com", "example.com", true},
		{"*.other.com", "example.com", false},
		{"*.notexample.com", "example.com", false},
		{"*.example.com", "foo.example.com", false},
		{"*.sub.example.com", "sub.example.com", true},

		{"example.com.evil.com", "example.com", false},
		{".example.com", "example.com", true},
		{"a.", "", true},
		{"a.com", "", false},
		{"", "", true},
		{"test.com", "example.com", false},

		{"192.168.1.1", "192.168.1.1", true},
		{"192.168.1.1", "192.168.1.2", false},
	}

	for _, tt := range tests {
		got := matchesDomain(tt.domain, tt.filter)
		if got != tt.want {
			t.Errorf("matchesDomain(%q, %q) = %v, want %v", tt.domain, tt.filter, got, tt.want)
		}
	}
}

func TestNewParser_DomainNormalization(t *testing.T) {
	p := New([]string{"Example.COM", ".sub.Example.COM"})

	if len(p.domainFilter) != 2 {
		t.Fatalf("expected 2 filters, got %d", len(p.domainFilter))
	}
	if p.domainFilter[0] != "example.com" {
		t.Errorf("expected lowercase domain, got %q", p.domainFilter[0])
	}
	if p.domainFilter[1] != "sub.example.com" {
		t.Errorf("expected leading dot stripped, got %q", p.domainFilter[1])
	}

	if len(p.domainFilterBytes) != 2 {
		t.Fatalf("expected 2 byte filters, got %d", len(p.domainFilterBytes))
	}
	if string(p.domainFilterBytes[0]) != "example.com" {
		t.Errorf("expected byte filter to match string filter, got %q", string(p.domainFilterBytes[0]))
	}
	if string(p.domainFilterBytes[1]) != "sub.example.com" {
		t.Errorf("expected byte filter to match string filter, got %q", string(p.domainFilterBytes[1]))
	}
}

func TestRawBytesMatchDomain(t *testing.T) {
	p := New([]string{"example.com"})

	if !p.rawBytesMatchDomain([]byte("CN=test.example.com")) {
		t.Error("expected match for bytes containing domain")
	}
	if p.rawBytesMatchDomain([]byte("CN=test.other.com")) {
		t.Error("expected no match for unrelated bytes")
	}
}

func TestRawBytesMatchDomain_Fold(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		pattern string
		want    bool
	}{
		{"exact match", "example.com", "example.com", true},
		{"subdomain match", "CN=test.example.com", "example.com", true},
		{"mixed case data", "CN=test.EXAMPLE.COM", "example.com", true},
		{"camel case data", "CN=test.Example.Com", "example.com", true},
		{"no match", "CN=test.other.com", "example.com", false},
		{"data shorter than pattern", "short", "longerpattern", false},
		{"empty data", "", "example.com", false},
		{"empty pattern", "anything", "", true},
		{"both empty", "", "", true},

		{"partial match at start", "examplx.com", "example.com", false},
		{"partial match rolls into full match", "exampl.example.com", "example.com", true},
		{"repeating characters", "eeeeexample.com", "example.com", true},
		{"case fold at sliding window boundary", "xAmPlE.cOm", "example.com", false},
		{"case fold sliding into match", "eXaMple.coexample.com", "example.com", true},
		{"single character match", "A", "a", true},
		{"single character mismatch", "B", "a", false},

		{"uppercase pattern lowercase data", "CN=test.example.com", "EXAMPLE.COM", true},
		{"uppercase both sides", "CN=test.EXAMPLE.COM", "EXAMPLE.COM", true},
		{"mixed case pattern", "CN=test.Example.Com", "Example.Com", true},
	}

	for _, tt := range tests {
		got := New([]string{tt.pattern}).rawBytesMatchDomain([]byte(tt.data))
		if got != tt.want {
			t.Errorf("rawBytesMatchDomain(%q) with pattern %q = %v, want %v", tt.data, tt.pattern, got, tt.want)
		}
	}
}

func BenchmarkRawBytesMatchDomain(b *testing.B) {
	p := New([]string{"example.com", "test.org", "mysite.io"})
	data := []byte("some random DER data with CN=app.example.com embedded in it, plus extra padding bytes to simulate realistic leaf size")

	for b.Loop() {
		p.rawBytesMatchDomain(data)
	}
}

func makeX509Leaf(t testing.TB, certDER []byte) []byte {
	t.Helper()
	var buf []byte
	buf = append(buf, 0, 0)
	buf = binary.BigEndian.AppendUint64(buf, uint64(time.Now().UnixMilli()))
	buf = binary.BigEndian.AppendUint16(buf, 0)
	buf = appendUint24(buf, len(certDER))
	buf = append(buf, certDER...)
	return buf
}

func appendUint24(b []byte, n int) []byte {
	return append(b, byte(n>>16), byte(n>>8), byte(n))
}

var precertTimestamp = time.UnixMilli(1700000000000).UTC()

var poisonExtension = pkix.Extension{
	Id:       asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 4, 3},
	Critical: true,
	Value:    []byte{0x05, 0x00},
}

func makePrecertLeaf(t testing.TB, certDER []byte) (leaf, extra []byte) {
	t.Helper()
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		t.Fatal(err)
	}
	return makePrecertLeafTBS(certDER, cert.RawTBSCertificate)
}

func makePrecertLeafTBS(certDER, tbs []byte) (leaf, extra []byte) {
	var buf []byte
	buf = append(buf, 0, 0)
	buf = binary.BigEndian.AppendUint64(buf, uint64(precertTimestamp.UnixMilli()))
	buf = binary.BigEndian.AppendUint16(buf, 1)
	buf = append(buf, make([]byte, 32)...)
	buf = appendUint24(buf, len(tbs))
	buf = append(buf, tbs...)
	buf = append(buf, 0, 0)

	var ed []byte
	ed = appendUint24(ed, len(certDER))
	ed = append(ed, certDER...)
	ed = appendUint24(ed, 0)
	return buf, ed
}

func makeTestCert(t testing.TB, cn string, dnsNames []string, ips []net.IP, emails []string, extra ...pkix.Extension) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(12345),
		Subject:         pkix.Name{CommonName: cn},
		NotBefore:       time.Now().Add(-time.Hour),
		NotAfter:        time.Now().Add(time.Hour),
		DNSNames:        dnsNames,
		IPAddresses:     ips,
		EmailAddresses:  emails,
		ExtraExtensions: extra,
		Issuer: pkix.Name{
			CommonName:   "Test CA",
			Organization: []string{"Test Org"},
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func TestParseMerkleTreeLeaf_TooShort(t *testing.T) {
	p := New(nil)
	_, err := p.parseMerkleTreeLeaf([]byte{0, 0, 0}, nil)
	if err == nil {
		t.Fatal("expected error for short data")
	}
}

func TestParseMerkleTreeLeaf_UnknownEntryType(t *testing.T) {
	p := New(nil)
	data := make([]byte, 12)
	binary.BigEndian.PutUint16(data[10:], 99)
	_, err := p.parseMerkleTreeLeaf(data, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown entry type") {
		t.Fatalf("expected unknown entry type error, got: %v", err)
	}
}

func TestParseX509Entry_TooShort(t *testing.T) {
	p := New(nil)
	_, err := p.parseX509Entry([]byte{0, 0}, time.Now())
	if err == nil {
		t.Fatal("expected error for short x509 entry")
	}
}

func TestParseX509Entry_Truncated(t *testing.T) {
	p := New(nil)
	_, err := p.parseX509Entry([]byte{0, 3, 0xe8, 1, 2, 3, 4, 5}, time.Now())
	if err == nil {
		t.Fatal("expected error for truncated data")
	}
}

func TestParseX509Entry_InvalidDER(t *testing.T) {
	p := New(nil)
	_, err := p.parseX509Entry([]byte{0, 0, 5, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, time.Now())
	if err == nil {
		t.Fatal("expected error for unparseable certificate")
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("expected wrapped x509 error, got: %v", err)
	}
}

func TestParseEntry_X509(t *testing.T) {
	der := makeTestCert(t, "test.example.com",
		[]string{"test.example.com", "www.example.com"},
		[]net.IP{net.ParseIP("10.0.0.1")},
		[]string{"admin@example.com"})
	leaf := makeX509Leaf(t, der)

	p := New(nil)
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 42, "https://ct.example.com/")
	if err != nil {
		t.Fatalf("ParseEntry error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.Index != 42 {
		t.Errorf("Index = %d, want 42", result.Index)
	}
	if result.LogURL != "https://ct.example.com/" {
		t.Errorf("LogURL = %q", result.LogURL)
	}
	if result.Serial == "" {
		t.Error("expected non-empty serial")
	}
	if result.Issuer == "" {
		t.Error("expected non-empty issuer")
	}
	if len(result.IPs) != 1 || result.IPs[0] != "10.0.0.1" {
		t.Errorf("IPs = %v, want [10.0.0.1]", result.IPs)
	}
	if len(result.Emails) != 1 || result.Emails[0] != "admin@example.com" {
		t.Errorf("Emails = %v", result.Emails)
	}
}

func TestParseEntry_Precert(t *testing.T) {
	der := makeTestCert(t, "precert.example.com", []string{"precert.example.com"}, nil, nil, poisonExtension)
	leaf, extra := makePrecertLeaf(t, der)

	p := New(nil)
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf, ExtraData: extra}, 7, "https://log.example.com/")
	if err != nil {
		t.Fatalf("ParseEntry error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if !result.IsPrecert {
		t.Error("expected IsPrecert = true")
	}
	if result.CommonName != "precert.example.com" {
		t.Errorf("CommonName = %q", result.CommonName)
	}
	if len(result.Domains) != 1 || result.Domains[0] != "precert.example.com" {
		t.Errorf("Domains = %v", result.Domains)
	}
	if result.Serial == "" {
		t.Error("expected non-empty serial")
	}
	if !result.Timestamp.Equal(precertTimestamp) {
		t.Errorf("Timestamp = %v, want %v", result.Timestamp, precertTimestamp)
	}
}

func makeTBSIssuedBy(t *testing.T, issuer pkix.Name) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	parent := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: issuer, NotBefore: precertTimestamp, NotAfter: precertTimestamp}
	child := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "leaf.example.com"}, NotBefore: precertTimestamp, NotAfter: precertTimestamp}
	der, err := x509.CreateCertificate(rand.Reader, child, parent, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert.RawTBSCertificate
}

func TestParseEntry_PrecertLeafIssuer(t *testing.T) {
	der := makeTestCert(t, "precert.example.com", []string{"precert.example.com"}, nil, nil, poisonExtension)
	precert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if precert.Issuer.CommonName == "Real CA" {
		t.Fatal("test setup: precertificate issuer must differ from leaf TBS issuer")
	}

	t.Run("leaf TBS issuer wins", func(t *testing.T) {
		tbs := makeTBSIssuedBy(t, pkix.Name{CommonName: "Real CA", Organization: []string{"Real Org"}})
		leaf, extra := makePrecertLeafTBS(der, tbs)
		result, err := New(nil).ParseEntry(ctlog.RawEntry{LeafInput: leaf, ExtraData: extra}, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		if result.Issuer != "Real CA" {
			t.Errorf("Issuer = %q, want %q", result.Issuer, "Real CA")
		}
	})

	t.Run("unparseable leaf TBS keeps precertificate issuer", func(t *testing.T) {
		leaf, extra := makePrecertLeafTBS(der, []byte{0x01, 0x02})
		result, err := New(nil).ParseEntry(ctlog.RawEntry{LeafInput: leaf, ExtraData: extra}, 0, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := precert.Issuer.CommonName; result.Issuer != want {
			t.Errorf("Issuer = %q, want %q", result.Issuer, want)
		}
	})
}

func TestParseEntry_PrecertDomainFilter(t *testing.T) {
	match := makeTestCert(t, "app.example.com", []string{"app.example.com"}, nil, nil, poisonExtension)
	matchLeaf, matchExtra := makePrecertLeaf(t, match)
	noMatch := makeTestCert(t, "app.other.com", []string{"app.other.com"}, nil, nil, poisonExtension)
	noMatchLeaf, noMatchExtra := makePrecertLeaf(t, noMatch)

	p := New([]string{"example.com"})

	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: matchLeaf, ExtraData: matchExtra}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil || !result.IsPrecert {
		t.Fatalf("expected precert result for matching domain, got %+v", result)
	}

	result, err = p.ParseEntry(ctlog.RawEntry{LeafInput: noMatchLeaf, ExtraData: noMatchExtra}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Error("expected nil result for non-matching precert domain")
	}
}

func TestParseEntry_PrecertTruncatedLeaf(t *testing.T) {
	der := makeTestCert(t, "precert.example.com", []string{"precert.example.com"}, nil, nil, poisonExtension)
	leaf, extra := makePrecertLeaf(t, der)

	p := New(nil)
	for name, n := range map[string]int{"header only": 12, "tbs truncated": 12 + 32 + 3 + 5} {
		t.Run(name, func(t *testing.T) {
			_, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf[:n], ExtraData: extra}, 0, "")
			if err == nil {
				t.Fatal("expected error for truncated precert leaf")
			}
		})
	}
}

func TestParseEntry_PrecertInvalidExtraData(t *testing.T) {
	der := makeTestCert(t, "precert.example.com", []string{"precert.example.com"}, nil, nil, poisonExtension)
	leaf, _ := makePrecertLeaf(t, der)

	tests := []struct {
		name  string
		extra []byte
	}{
		{"too short for length prefix", []byte{0, 0}},
		{"truncated certificate", []byte{0, 0, 10, 1, 2}},
		{"invalid DER", []byte{0, 0, 4, 0xff, 0xff, 0xff, 0xff}},
	}

	p := New(nil)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf, ExtraData: tt.extra}, 0, "")
			if err == nil {
				t.Fatalf("expected error, got result %+v", result)
			}
		})
	}
}

func TestParseEntry_DomainFilter_Match(t *testing.T) {
	der := makeTestCert(t, "app.example.com", []string{"app.example.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	p := New([]string{"example.com"})
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for matching domain")
	}
}

func TestParseEntry_DomainFilter_NoMatch(t *testing.T) {
	der := makeTestCert(t, "app.other.com", []string{"app.other.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	p := New([]string{"example.com"})
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Error("expected nil result for non-matching domain")
	}
}

func TestParseEntry_MatchedDomains(t *testing.T) {
	der := makeTestCert(t, "WoSign EV SSL Pro CA", []string{"app.example.com", "other.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	p := New([]string{"example.com"})
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for matching domain")
	}
	if len(result.MatchedDomains) != 1 || result.MatchedDomains[0] != "app.example.com" {
		t.Errorf("MatchedDomains = %v, want [app.example.com]", result.MatchedDomains)
	}
	if len(result.Domains) != 2 {
		t.Errorf("Domains = %v, want all names kept", result.Domains)
	}
}

func TestParseEntry_MatchedDomainsUnsetWithoutFilter(t *testing.T) {
	der := makeTestCert(t, "app.example.com", []string{"app.example.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	p := New(nil)
	result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.MatchedDomains != nil {
		t.Errorf("MatchedDomains = %v, want nil without filter", result.MatchedDomains)
	}
}

func TestResultMatchesDomain(t *testing.T) {
	p := New([]string{"example.com"})

	tests := []struct {
		name   string
		result *ctlog.CertResult
		want   bool
	}{
		{"domain match", &ctlog.CertResult{Domains: []string{"sub.example.com"}}, true},
		{"no match", &ctlog.CertResult{Domains: []string{"other.com"}}, false},
		{"ip match", &ctlog.CertResult{IPs: []string{"example.com"}}, true},
		{"empty", &ctlog.CertResult{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := p.resultMatchesDomain(tt.result)
			if got != tt.want {
				t.Errorf("resultMatchesDomain() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildResult_IssuerFallback(t *testing.T) {
	der := makeTestCert(t, "test.com", nil, nil, nil)
	cert, _ := x509.ParseCertificate(der)
	p := New(nil)
	info := &ctlog.CertInfo{Cert: cert, Index: 1, Timestamp: time.Now()}
	result := p.buildResult(info, "https://log/")
	if result.Issuer == "" {
		t.Error("expected non-empty issuer")
	}
}

func TestBuildResult_CommonNameDomains(t *testing.T) {
	tests := []struct {
		name        string
		cn          string
		dnsNames    []string
		wantDomains []string
	}{
		{"hostname cn", "app.example.com", []string{"app.example.com"}, []string{"app.example.com"}},
		{"wildcard cn", "*.example.com", nil, []string{"*.example.com"}},
		{"non-hostname cn", "WoSign EV SSL Pro CA", []string{"app.example.com"}, []string{"app.example.com"}},
		{"cn without dot", "localhost", nil, nil},
		{"cn with invalid chars", "exa mple.com", nil, nil},
		{"cn mixed case", "App.Example.COM", nil, []string{"app.example.com"}},
		{"ip cn", "192.0.2.1", nil, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			der := makeTestCert(t, tt.cn, tt.dnsNames, nil, nil)
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				t.Fatal(err)
			}
			p := New(nil)
			result := p.buildResult(&ctlog.CertInfo{Cert: cert, Timestamp: time.Now()}, "")

			if len(result.Domains) != len(tt.wantDomains) {
				t.Fatalf("Domains = %v, want %v", result.Domains, tt.wantDomains)
			}
			got := make(map[string]bool, len(result.Domains))
			for _, d := range result.Domains {
				got[d] = true
			}
			for _, want := range tt.wantDomains {
				if !got[want] {
					t.Errorf("Domains = %v, missing %q", result.Domains, want)
				}
			}
			if result.CommonName != tt.cn {
				t.Errorf("CommonName = %q, want %q", result.CommonName, tt.cn)
			}
		})
	}
}

func TestBuildResult_DomainsSorted(t *testing.T) {
	der := makeTestCert(t, "h.example.com", []string{"g.example.com", "b.example.com", "f.example.com", "a.example.com", "e.example.com", "c.example.com", "d.example.com"}, nil, nil)
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	result := p.buildResult(&ctlog.CertInfo{Cert: cert, Timestamp: time.Now()}, "")

	want := []string{"a.example.com", "b.example.com", "c.example.com", "d.example.com", "e.example.com", "f.example.com", "g.example.com", "h.example.com"}
	if !slices.Equal(result.Domains, want) {
		t.Errorf("Domains = %v, want %v", result.Domains, want)
	}
}

func TestRawBytesMatchDomain_WorstCase(t *testing.T) {
	data := bytes.Repeat([]byte("A"), 1_000_000)

	patternStr := strings.Repeat("a", 249) + "b"
	pattern := []byte(patternStr)

	got := New([]string{string(pattern)}).rawBytesMatchDomain(data)
	if got != false {
		t.Errorf("expected false, got %v", got)
	}
}

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"example.com", "example.com"},
		{"  Example.COM  ", "example.com"},
		{"example.com.", "example.com"},
		{".example.com", "example.com"},
		{"*.example.com", "example.com"},
		{"*.example.com.", "example.com"},
		{"_dmarc.example.com", "_dmarc.example.com"},
		{"xn--mnchen-3ya.de", "xn--mnchen-3ya.de"},
	}
	for _, tt := range tests {
		got, err := NormalizeDomain(tt.in)
		if err != nil {
			t.Errorf("NormalizeDomain(%q) error: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("NormalizeDomain(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeDomain_Rejected(t *testing.T) {
	for _, in := range []string{"", "   ", ".", "..", "*."} {
		if _, err := NormalizeDomain(in); err == nil {
			t.Errorf("NormalizeDomain(%q) expected error", in)
		}
	}
}

func TestParseEntry_WildcardFilterMatchesApexAndSubdomain(t *testing.T) {
	der := makeTestCert(t, "app.example.com", []string{"app.example.com", "example.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	filter, err := NormalizeDomain("*.example.com")
	if err != nil {
		t.Fatal(err)
	}
	result, err := New([]string{filter}).ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for wildcard filter")
	}
	if len(result.MatchedDomains) != 2 {
		t.Errorf("MatchedDomains = %v, want apex and subdomain", result.MatchedDomains)
	}
}

func TestParseEntry_TrailingDotFilter(t *testing.T) {
	der := makeTestCert(t, "app.example.com", []string{"app.example.com"}, nil, nil)
	leaf := makeX509Leaf(t, der)

	filter, err := NormalizeDomain("example.com.")
	if err != nil {
		t.Fatal(err)
	}
	result, err := New([]string{filter}).ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for trailing-dot filter")
	}
}

func TestNormalizeDomain_IP(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"203.0.113.7", "203.0.113.7"},
		{"::ffff:203.0.113.7", "203.0.113.7"},
		{"2001:0DB8:0:0::1", "2001:db8::1"},
	}
	for _, tt := range tests {
		got, err := NormalizeDomain(tt.in)
		if err != nil {
			t.Errorf("NormalizeDomain(%q) error: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("NormalizeDomain(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestParseEntry_IPv4SANFilter(t *testing.T) {
	der := makeTestCert(t, "app.example.com", nil, []net.IP{net.ParseIP("203.0.113.7")}, nil)
	leaf := makeX509Leaf(t, der)

	filter, err := NormalizeDomain("203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	result, err := New([]string{filter}).ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for IPv4 SAN filter")
	}
}

func TestParseEntry_IPv6SANNonCanonicalFilter(t *testing.T) {
	der := makeTestCert(t, "app.example.com", nil, []net.IP{net.ParseIP("2001:db8::1")}, nil)
	leaf := makeX509Leaf(t, der)

	filter, err := NormalizeDomain("2001:0DB8:0000::0001")
	if err != nil {
		t.Fatal(err)
	}
	result, err := New([]string{filter}).ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for IPv6 SAN filter")
	}
}

func TestParseEntry_IPMatchReturnsAllNames(t *testing.T) {
	der := makeTestCert(t, "app.example.com", []string{"app.example.com", "other.net"},
		[]net.IP{net.ParseIP("203.0.113.7")}, nil)
	leaf := makeX509Leaf(t, der)

	result, err := New([]string{"203.0.113.7"}).ParseEntry(ctlog.RawEntry{LeafInput: leaf}, 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result for IP filter")
	}
	slices.Sort(result.Domains)
	slices.Sort(result.MatchedDomains)
	if !slices.Equal(result.MatchedDomains, result.Domains) {
		t.Errorf("MatchedDomains = %v, want all Domains %v", result.MatchedDomains, result.Domains)
	}
	if len(result.Domains) != 2 {
		t.Errorf("Domains = %v, want 2 names", result.Domains)
	}
}

func TestNormalizeDomain_IDN(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"München.de", "xn--mnchen-3ya.de"},
		{"  MÜNCHEN.de.", "xn--mnchen-3ya.de"},
		{"faß.de", "xn--fa-hia.de"},
		{"*.münchen.de", "xn--mnchen-3ya.de"},
	}
	for _, tt := range tests {
		got, err := NormalizeDomain(tt.in)
		if err != nil {
			t.Errorf("NormalizeDomain(%q) error: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("NormalizeDomain(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNormalizeDomain_InvalidIDN(t *testing.T) {
	if _, err := NormalizeDomain("münch!en.de"); err == nil {
		t.Error("expected error for invalid internationalised name")
	}
}

func FuzzParseEntry(f *testing.F) {
	der := makeTestCert(f, "test.example.com", []string{"test.example.com"},
		[]net.IP{net.ParseIP("203.0.113.7")}, []string{"admin@example.com"})
	f.Add(makeX509Leaf(f, der), []byte(nil))
	leaf, extra := makePrecertLeaf(f, makeTestCert(f, "precert.example.com",
		[]string{"precert.example.com"}, nil, nil, poisonExtension))
	f.Add(leaf, extra)

	p := New([]string{"example.com", "203.0.113.7", "2001:db8::1"})
	f.Fuzz(func(t *testing.T, leaf, extra []byte) {
		result, err := p.ParseEntry(ctlog.RawEntry{LeafInput: leaf, ExtraData: extra}, 42, "")
		if err == nil && result != nil && result.Index != 42 {
			t.Fatalf("Index = %d, want 42", result.Index)
		}
	})
}

func TestParseEntry_FilterMatrix(t *testing.T) {
	tests := []struct {
		name    string
		cn      string
		dns     []string
		ips     []net.IP
		filters []string
		want    []string
	}{
		{
			name:    "exact",
			dns:     []string{"a.example.com"},
			filters: []string{"a.example.com"},
			want:    []string{"a.example.com"},
		},
		{
			name:    "subdomain",
			dns:     []string{"x.a.example.com", "other.org"},
			filters: []string{"example.com"},
			want:    []string{"x.a.example.com"},
		},
		{
			name:    "wildcard matches apex filter",
			dns:     []string{"*.example.com"},
			filters: []string{"example.com"},
			want:    []string{"*.example.com"},
		},
		{
			name:    "wildcard does not match deeper filter",
			dns:     []string{"*.example.com"},
			filters: []string{"www.example.com"},
		},
		{
			name:    "apex and subdomain in one cert",
			dns:     []string{"example.com", "sub.example.com"},
			filters: []string{"example.com"},
			want:    []string{"example.com", "sub.example.com"},
		},
		{
			name:    "sibling suffix is not a label match",
			dns:     []string{"notexample.com"},
			filters: []string{"example.com"},
		},
		{
			name:    "pattern bytes present without label boundary",
			dns:     []string{"example.com"},
			filters: []string{"ample.com"},
		},
		{
			name:    "mixed-case SAN",
			dns:     []string{"MiXeD.Example.COM"},
			filters: []string{"EXAMPLE.com"},
			want:    []string{"mixed.example.com"},
		},
		{
			name:    "mixed-case filter",
			dns:     []string{"api.example.com"},
			filters: []string{"API.Example.Com"},
			want:    []string{"api.example.com"},
		},
		{
			name:    "several filters, one matches",
			dns:     []string{"a.example.org", "b.example.net"},
			filters: []string{"nomatch.invalid", "example.net", "example.com"},
			want:    []string{"b.example.net"},
		},
		{
			name:    "filters match nothing",
			dns:     []string{"a.example.com"},
			filters: []string{"nomatch.invalid", "other.net"},
		},
		{
			name:    "common name only",
			cn:      "cn.example.com",
			filters: []string{"example.com"},
			want:    []string{"cn.example.com"},
		},
		{
			name:    "IPv4 octets in ASCII upper range",
			dns:     []string{"host.example.net"},
			ips:     []net.IP{net.ParseIP("65.90.77.1")},
			filters: []string{"65.90.77.1"},
			want:    []string{"host.example.net"},
		},
		{
			name:    "IPv4 octets above 0x7f",
			dns:     []string{"host.example.net"},
			ips:     []net.IP{net.ParseIP("192.168.1.1")},
			filters: []string{"192.168.1.1"},
			want:    []string{"host.example.net"},
		},
		{
			name:    "IPv4 no match",
			dns:     []string{"host.example.net"},
			ips:     []net.IP{net.ParseIP("198.51.100.2")},
			filters: []string{"203.0.113.7"},
		},
		{
			name:    "IPv6 non-canonical filter",
			dns:     []string{"host.example.net"},
			ips:     []net.IP{net.ParseIP("2001:db8::1")},
			filters: []string{"2001:0DB8:0000::0001"},
			want:    []string{"host.example.net"},
		},
		{
			name:    "IPv4-mapped IPv6 filter",
			dns:     []string{"host.example.net"},
			ips:     []net.IP{net.ParseIP("203.0.113.7")},
			filters: []string{"::ffff:203.0.113.7"},
			want:    []string{"host.example.net"},
		},
		{
			name:    "IDN filter against punycode SAN",
			dns:     []string{"xn--mnchen-3ya.de"},
			filters: []string{"münchen.de"},
			want:    []string{"xn--mnchen-3ya.de"},
		},
		{
			name:    "IDN uppercase filter",
			dns:     []string{"xn--mnchen-3ya.de"},
			filters: []string{"MÜNCHEN.de"},
			want:    []string{"xn--mnchen-3ya.de"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			der := makeTestCert(t, tt.cn, tt.dns, tt.ips, nil)
			leaf, extra := makePrecertLeaf(t, der)
			entries := map[string]ctlog.RawEntry{
				"x509":    {LeafInput: makeX509Leaf(t, der)},
				"precert": {LeafInput: leaf, ExtraData: extra},
			}

			var filters []string
			for _, f := range tt.filters {
				n, err := NormalizeDomain(f)
				if err != nil {
					t.Fatal(err)
				}
				filters = append(filters, n)
			}
			// The padded list is past the prefilter cutoff, so ParseEntry skips the raw-bytes scan.
			var pad []string
			for i := range maxPrefilterFilters {
				pad = append(pad, fmt.Sprintf("pad-%d.invalid", i))
			}
			parsers := map[string]*Parser{
				"prefilter": New(filters),
				"parse":     New(append(slices.Clone(filters), pad...)),
			}

			for mode, p := range parsers {
				for kind, entry := range entries {
					result, err := p.ParseEntry(entry, 0, "")
					if err != nil {
						t.Fatalf("%s/%s: unexpected error: %v", mode, kind, err)
					}
					if tt.want == nil {
						if result != nil {
							t.Errorf("%s/%s: matched %v, want no match", mode, kind, result.MatchedDomains)
						}
						continue
					}
					if result == nil {
						t.Fatalf("%s/%s: no match, want %v", mode, kind, tt.want)
					}
					if !slices.Equal(result.MatchedDomains, tt.want) {
						t.Errorf("%s/%s: MatchedDomains = %v, want %v", mode, kind, result.MatchedDomains, tt.want)
					}
				}
			}
		})
	}
}

func oracleContainsFold(data, pattern []byte) bool {
	return bytes.Contains(asciiLowerCopy(data), asciiLowerCopy(pattern))
}

func asciiLowerCopy(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

func FuzzRawBytesMatchDomain(f *testing.F) {
	der := makeTestCert(f, "test.example.com", []string{"test.example.com"},
		[]net.IP{net.ParseIP("203.0.113.7")}, nil)
	f.Add(makeX509Leaf(f, der), "example.com\n203.0.113.7")
	f.Add([]byte("CN=ABC.EXAMPLE.com"), "example.com\nexample.org")
	f.Add([]byte{0x41, 0x5a, 0x4d, 0x01}, "65.90.77.1")
	f.Add([]byte("xyz"), "")

	f.Fuzz(func(t *testing.T, data []byte, filters string) {
		p := New(strings.Split(filters, "\n"))
		want := false
		for _, pattern := range p.domainFilterBytes {
			if oracleContainsFold(data, pattern) {
				want = true
				break
			}
		}
		if want && !p.rawBytesMatchDomain(data) {
			t.Fatalf("rawBytesMatchDomain false, oracle true: data %q, filters %q", data, filters)
		}
	})
}
