package ctlog_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

func selfSigned(t *testing.T, name string) (certDER, tbsDER []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Unix(1700000000, 0),
		NotAfter:     time.Unix(1800000000, 0),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return der, cert.RawTBSCertificate
}

func u24(v []byte) []byte {
	n := len(v)
	return append([]byte{byte(n >> 16), byte(n >> 8), byte(n)}, v...)
}

func TestTiledSourceThroughCertParser(t *testing.T) {
	x509Der, _ := selfSigned(t, "x509.example.com")
	preDer, preTBS := selfSigned(t, "precert.example.com")

	ts := uint64(time.Now().UnixMilli())
	x509Tile := binary.BigEndian.AppendUint64(nil, ts)
	x509Tile = binary.BigEndian.AppendUint16(x509Tile, 0)
	x509Tile = append(x509Tile, u24(x509Der)...)
	x509Tile = binary.BigEndian.AppendUint16(x509Tile, 0)
	x509Tile = binary.BigEndian.AppendUint16(x509Tile, 0)

	preTile := binary.BigEndian.AppendUint64(nil, ts)
	preTile = binary.BigEndian.AppendUint16(preTile, 1)
	preTile = append(preTile, make([]byte, 32)...)
	preTile = append(preTile, u24(preTBS)...)
	preTile = binary.BigEndian.AppendUint16(preTile, 0)
	preTile = append(preTile, u24(preDer)...)
	preTile = binary.BigEndian.AppendUint16(preTile, 32)
	preTile = append(preTile, make([]byte, 32)...)

	tile := append(slices.Clone(x509Tile), preTile...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checkpoint":
			w.Write([]byte("log.example.com/2027h1\n2\nhash\n\n"))
		case "/tile/data/000.p/2":
			w.Write(tile)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	src := ctlog.NewTiledSource(srv.URL, 5*time.Second, 0)
	size, err := src.TreeSize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := src.Entries(ctx, 0, size-1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}

	parser := certparser.New(nil)
	wantDomains := []string{"x509.example.com", "precert.example.com"}
	wantPrecert := []bool{false, true}
	for i, raw := range entries {
		result, err := parser.ParseEntry(raw, int64(i), srv.URL)
		if err != nil {
			t.Fatalf("entry %d: ParseEntry() error: %v", i, err)
		}
		if result == nil {
			t.Fatalf("entry %d: no result", i)
		}
		if !slices.Contains(result.Domains, wantDomains[i]) {
			t.Errorf("entry %d domains = %v, want %s", i, result.Domains, wantDomains[i])
		}
		if result.IsPrecert != wantPrecert[i] {
			t.Errorf("entry %d IsPrecert = %v, want %v", i, result.IsPrecert, wantPrecert[i])
		}
	}
}
