package certparser

import (
	"bytes"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
	"golang.org/x/net/idna"
)

// Past this many filters, scanning each leaf once per filter costs more than parsing it.
const maxPrefilterFilters = 64

type Parser struct {
	domainFilter      []string
	domainFilterBytes [][]byte
}

func NormalizeDomain(s string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(s))
	d = strings.TrimPrefix(d, "*.")
	d = strings.TrimPrefix(d, ".")
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return "", fmt.Errorf("invalid domain filter %q", s)
	}
	if strings.IndexFunc(d, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		ascii, err := idna.Lookup.ToASCII(d)
		if err != nil {
			return "", fmt.Errorf("invalid domain filter %q: %w", s, err)
		}
		d = ascii
	}
	if addr, err := netip.ParseAddr(d); err == nil {
		return addr.Unmap().String(), nil
	}
	return d, nil
}

func New(domains []string) *Parser {
	lower := make([]string, len(domains))
	lowerBytes := make([][]byte, 0, len(domains))
	for i, d := range domains {
		lower[i] = strings.ToLower(strings.TrimPrefix(d, "."))
		lowerBytes = append(lowerBytes, []byte(lower[i]))
		if addr, err := netip.ParseAddr(lower[i]); err == nil {
			lowerBytes = append(lowerBytes, appendASCIILower(nil, addr.AsSlice()))
		}
	}
	return &Parser{
		domainFilter:      lower,
		domainFilterBytes: lowerBytes,
	}
}

func (p *Parser) ParseEntry(entry ctlog.RawEntry, index int64, logURL string) (*ctlog.CertResult, error) {
	if len(p.domainFilter) > 0 && len(p.domainFilter) <= maxPrefilterFilters && !p.rawBytesMatchDomain(entry.LeafInput) {
		return nil, nil
	}

	certInfo, err := p.parseMerkleTreeLeaf(entry.LeafInput, entry.ExtraData)
	if err != nil {
		return nil, err
	}

	if certInfo == nil || certInfo.Cert == nil {
		return nil, nil
	}
	certInfo.Index = index

	result := p.buildResult(certInfo, logURL)

	if len(p.domainFilter) > 0 {
		if !p.resultMatchesDomain(result) {
			return nil, nil
		}
		result.MatchedDomains = p.matchedDomains(result)
	}

	return result, nil
}

func (p *Parser) matchedDomains(result *ctlog.CertResult) []string {
	if p.ipMatches(result.IPs) {
		return result.Domains
	}
	matched := []string{}
	for _, domain := range result.Domains {
		for _, filter := range p.domainFilter {
			if matchesDomain(domain, filter) {
				matched = append(matched, domain)
				break
			}
		}
	}
	return matched
}

var lowerBufPool = sync.Pool{New: func() any { return new([]byte) }}

func (p *Parser) rawBytesMatchDomain(data []byte) bool {
	buf := lowerBufPool.Get().(*[]byte)
	defer lowerBufPool.Put(buf)
	*buf = appendASCIILower((*buf)[:0], data)
	for _, domainBytes := range p.domainFilterBytes {
		if bytes.Contains(*buf, domainBytes) {
			return true
		}
	}
	return false
}

func appendASCIILower(dst, src []byte) []byte {
	n := len(dst)
	dst = slices.Grow(dst, len(src))[:n+len(src)]
	out := dst[n:]
	for i, c := range src {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return dst
}

// Version (1) | MerkleLeafType (1) | Timestamp (8) | LogEntryType (2) | Entry data...
func (p *Parser) parseMerkleTreeLeaf(data, extraData []byte) (*ctlog.CertInfo, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("leaf data too short: %d bytes", len(data))
	}

	timestamp := binary.BigEndian.Uint64(data[2:10])
	if timestamp > math.MaxInt64 {
		return nil, fmt.Errorf("timestamp overflow: %d", timestamp)
	}
	ts := time.UnixMilli(int64(timestamp))
	entryType := binary.BigEndian.Uint16(data[10:12])

	switch entryType {
	case 0: // x509_entry
		return p.parseX509Entry(data[12:], ts)
	case 1: // precert_entry
		return p.parsePrecertEntry(data[12:], extraData, ts)
	default:
		return nil, fmt.Errorf("unknown entry type: %d", entryType)
	}
}

func (p *Parser) parseX509Entry(data []byte, timestamp time.Time) (*ctlog.CertInfo, error) {
	if len(data) < 3 {
		return nil, fmt.Errorf("x509 entry data too short")
	}

	certLen := int(data[0])<<16 | int(data[1])<<8 | int(data[2])
	data = data[3:]

	if len(data) < certLen {
		return nil, fmt.Errorf("certificate data truncated: need %d, have %d", certLen, len(data))
	}

	cert, err := x509.ParseCertificate(data[:certLen])
	if err != nil {
		return nil, fmt.Errorf("parsing x509 certificate: %w", err)
	}

	return &ctlog.CertInfo{
		Cert:      cert,
		IsPrecert: false,
		Timestamp: timestamp,
	}, nil
}

func (p *Parser) parsePrecertEntry(data, extra []byte, timestamp time.Time) (*ctlog.CertInfo, error) {
	if len(data) < 32+3 {
		return nil, fmt.Errorf("precert entry data too short")
	}
	tbsLen := int(data[32])<<16 | int(data[33])<<8 | int(data[34])
	if len(data)-35 < tbsLen {
		return nil, fmt.Errorf("TBS certificate data truncated")
	}

	if len(extra) < 3 {
		return nil, fmt.Errorf("precert extra_data too short: %d bytes", len(extra))
	}

	certLen := int(extra[0])<<16 | int(extra[1])<<8 | int(extra[2])
	extra = extra[3:]

	if len(extra) < certLen {
		return nil, fmt.Errorf("precertificate truncated: need %d, have %d", certLen, len(extra))
	}

	cert, err := x509.ParseCertificate(extra[:certLen])
	if err != nil {
		return nil, fmt.Errorf("parsing precertificate: %w", err)
	}

	if issuer, err := parseTBSIssuer(data[35 : 35+tbsLen]); err == nil {
		cert.Issuer = issuer
	}

	return &ctlog.CertInfo{
		Cert:      cert,
		IsPrecert: true,
		Timestamp: timestamp,
	}, nil
}

type tbsCertificateHead struct {
	Version            int `asn1:"optional,explicit,default:0,tag:0"`
	SerialNumber       asn1.RawValue
	SignatureAlgorithm asn1.RawValue
	Issuer             asn1.RawValue
}

func parseTBSIssuer(tbs []byte) (pkix.Name, error) {
	var head tbsCertificateHead
	if _, err := asn1.Unmarshal(tbs, &head); err != nil {
		return pkix.Name{}, err
	}
	var rdns pkix.RDNSequence
	if _, err := asn1.Unmarshal(head.Issuer.FullBytes, &rdns); err != nil {
		return pkix.Name{}, err
	}
	var name pkix.Name
	name.FillFromRDNSequence(&rdns)
	return name, nil
}

func (p *Parser) buildResult(info *ctlog.CertInfo, logURL string) *ctlog.CertResult {
	cert := info.Cert

	domainSet := make(map[string]struct{})
	if cn := strings.ToLower(cert.Subject.CommonName); isHostname(cn) {
		domainSet[cn] = struct{}{}
	}
	for _, name := range cert.DNSNames {
		domainSet[strings.ToLower(name)] = struct{}{}
	}

	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	slices.Sort(domains)

	ips := make([]string, 0, len(cert.IPAddresses))
	for _, ip := range cert.IPAddresses {
		ips = append(ips, ip.String())
	}

	emails := make([]string, 0, len(cert.EmailAddresses))
	emails = append(emails, cert.EmailAddresses...)

	issuer := cert.Issuer.CommonName
	if issuer == "" && len(cert.Issuer.Organization) > 0 {
		issuer = cert.Issuer.Organization[0]
	}

	serial := ""
	if cert.SerialNumber != nil {
		serial = fmt.Sprintf("%x", cert.SerialNumber)
	}

	return &ctlog.CertResult{
		Index:      info.Index,
		Timestamp:  info.Timestamp,
		Domains:    domains,
		IPs:        ips,
		Emails:     emails,
		CommonName: cert.Subject.CommonName,
		Issuer:     issuer,
		NotBefore:  cert.NotBefore,
		NotAfter:   cert.NotAfter,
		IsPrecert:  info.IsPrecert,
		LogURL:     logURL,
		Serial:     serial,
	}
}

func isHostname(name string) bool {
	name = strings.TrimPrefix(name, "*.")
	if !strings.Contains(name, ".") {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

func (p *Parser) resultMatchesDomain(result *ctlog.CertResult) bool {
	for _, domain := range result.Domains {
		for _, filter := range p.domainFilter {
			if matchesDomain(domain, filter) {
				return true
			}
		}
	}
	return p.ipMatches(result.IPs)
}

func (p *Parser) ipMatches(ips []string) bool {
	for _, ip := range ips {
		if slices.Contains(p.domainFilter, ip) {
			return true
		}
	}
	return false
}

func matchesDomain(domain, filter string) bool {
	if domain == filter {
		return true
	}

	return len(domain) > len(filter) && domain[len(domain)-len(filter)-1] == '.' && strings.HasSuffix(domain, filter)
}
