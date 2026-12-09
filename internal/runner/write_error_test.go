package runner

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/big"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/certparser"
	"github.com/TheArqsz/ct-hulhu/internal/output"
)

const fullDevice = "/dev/full"

func requireDevFull(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(fullDevice); err != nil {
		t.Skip("/dev/full not available")
	}
}

func certLeafB64(t *testing.T) string {
	t.Helper()
	return certLeafNamesB64(t, "example.com")
}

// certLeafNamesB64 returns a base64 MerkleTreeLeaf holding a certificate for
// names, the first of which is the common name.
func certLeafNamesB64(t *testing.T, names ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	buf := []byte{0, 0}
	buf = binary.BigEndian.AppendUint64(buf, uint64(time.Now().UnixMilli()))
	buf = binary.BigEndian.AppendUint16(buf, 0)
	buf = append(buf, byte(len(der)>>16), byte(len(der)>>8), byte(len(der)))
	buf = append(buf, der...)
	return base64.StdEncoding.EncodeToString(buf)
}

func okStatus(int64, int64) int { return http.StatusOK }

func TestScrapeLog_WriteErrorKeepsResumeState(t *testing.T) {
	requireDevFull(t)
	configureLogger(true, false, true)
	srv := newFakeLog(t, 40, certLeafB64(t), okStatus)
	stateDir := t.TempDir()
	seed := &Runner{opts: &Options{StateDir: stateDir}}
	seed.saveProgress(srv.srv.URL, 40, 5, 6)

	writer, err := output.NewWriter(fullDevice, false, "domains", true)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(&Options{
		Start:     -1,
		Timeout:   5,
		BatchSize: 10,
		Workers:   4,
		Resume:    true,
		StateDir:  stateDir,
		Output:    fullDevice,
	})
	if _, err := r.scrapeLog(context.Background(), logTarget{url: srv.srv.URL}, certparser.New(nil), writer); err == nil {
		t.Fatal("scrapeLog() = nil, want a write error")
	}

	p := seed.loadProgress(srv.srv.URL)
	if p == nil || p.LastIndex != 5 {
		t.Errorf("progress after write failure = %+v, want LastIndex 5", p)
	}
}

func TestScrapeTargets_WriteErrorStopsBeforeNextLog(t *testing.T) {
	requireDevFull(t)
	configureLogger(true, false, true)
	first := newFakeLog(t, 40, certLeafB64(t), okStatus)
	second := newFakeLog(t, 40, certLeafB64(t), okStatus)

	writer, err := output.NewWriter(fullDevice, false, "domains", false)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	r := New(&Options{
		Start:     -1,
		Timeout:   5,
		BatchSize: 10,
		Workers:   4,
		StateDir:  t.TempDir(),
		Output:    fullDevice,
	})
	targets := []logTarget{{url: first.srv.URL}, {url: second.srv.URL}}
	err = r.scrapeTargets(context.Background(), targets, certparser.New(nil), writer)
	if !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "writing output") {
		t.Errorf("scrapeTargets() = %v, want a writing output error wrapping ENOSPC", err)
	}
	if n := len(second.requestedStarts()); n != 0 {
		t.Errorf("second log got %d get-entries requests, want 0", n)
	}
}
