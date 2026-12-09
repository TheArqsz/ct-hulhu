package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

func testResult(domains []string) *ctlog.CertResult {
	return &ctlog.CertResult{
		Index:      1,
		Timestamp:  time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		Domains:    domains,
		IPs:        []string{"1.2.3.4"},
		Emails:     []string{"admin@example.com"},
		CommonName: "example.com",
		Issuer:     "Test CA",
		NotBefore:  time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:   time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
		Serial:     "abc123",
		LogURL:     "https://ct.example.com/log/",
	}
}

func TestWriter_DomainDedup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r := testResult([]string{"example.com", "sub.example.com"})
	w.WriteResult(r)
	w.WriteResult(r)
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 2 {
		t.Errorf("expected 2 deduplicated lines, got %d: %v", len(lines), lines)
	}
}

func TestWriter_IPOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "ips", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))
	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 1 || lines[0] != "1.2.3.4" {
		t.Errorf("expected [1.2.3.4], got %v", lines)
	}
}

func TestWriter_EmailOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "emails", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 1 || lines[0] != "admin@example.com" {
		t.Errorf("expected [admin@example.com], got %v", lines)
	}
}

func TestWriter_AllFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "all", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	// domains + ips + emails = 3
	if len(lines) != 3 {
		t.Errorf("expected 3 lines (domain+ip+email), got %d: %v", len(lines), lines)
	}
}

func TestWriter_MatchedDomainsOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r := testResult([]string{"app.example.com", "other.com", "example.com"})
	r.MatchedDomains = []string{"app.example.com"}
	w.WriteResult(r)
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 1 || lines[0] != "app.example.com" {
		t.Errorf("expected only matched domain, got %v", lines)
	}
}

func TestWriter_MatchedDomainsEmptyPrintsNoDomains(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r := testResult([]string{"other.com"})
	r.MatchedDomains = []string{}
	w.WriteResult(r)
	w.Close()

	data, _ := os.ReadFile(path)
	if lines := nonEmptyLines(string(data)); len(lines) != 0 {
		t.Errorf("expected no domain lines, got %v", lines)
	}
}

func TestWriter_JSONKeepsAllDomains(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	w, err := NewWriter(path, true, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r := testResult([]string{"app.example.com", "other.com"})
	r.MatchedDomains = []string{"app.example.com"}
	w.WriteResult(r)
	w.Close()

	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "other.com") {
		t.Errorf("JSON output should keep all domains: %s", data)
	}
	if strings.Contains(string(data), "matched") {
		t.Errorf("JSON output should not expose MatchedDomains: %s", data)
	}
}

func TestWriter_CertLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "certs", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	content := string(data)
	if !strings.Contains(content, "issuer=Test CA") {
		t.Errorf("cert line missing issuer: %q", content)
	}
	if !strings.Contains(content, "2025-12-31") {
		t.Errorf("cert line missing date: %q", content)
	}
}

func TestWriter_JSONMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	w, err := NewWriter(path, true, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 1 {
		t.Errorf("expected 1 JSON line, got %d", len(lines))
	}

	var jr JSONResult
	if err := json.Unmarshal([]byte(lines[0]), &jr); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if jr.Serial != "abc123" {
		t.Errorf("Serial = %q, want %q", jr.Serial, "abc123")
	}
	if jr.Issuer != "Test CA" {
		t.Errorf("Issuer = %q, want %q", jr.Issuer, "Test CA")
	}
}

func TestWriter_JSONMode_EmptySerial(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	w, err := NewWriter(path, true, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r1 := testResult([]string{"a.com"})
	r1.Serial = ""
	r1.Index = 100

	r2 := testResult([]string{"b.com"})
	r2.Serial = ""
	r2.Index = 200

	w.WriteResult(r1)
	w.WriteResult(r2)
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 2 {
		t.Errorf("expected 2 JSON lines for different certs with empty serial, got %d", len(lines))
	}
}

func TestWriter_Stdout(t *testing.T) {
	w, err := NewWriter("", false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("Close() error: %v", err)
	}
}

func TestWriter_Stats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	if w.Stats() != 0 {
		t.Errorf("initial Stats() = %d, want 0", w.Stats())
	}

	w.WriteResult(testResult([]string{"a.com", "b.com"}))
	if w.Stats() != 2 {
		t.Errorf("Stats() = %d, want 2", w.Stats())
	}

	w.WriteResult(testResult([]string{"a.com"}))
	if w.Stats() != 2 {
		t.Errorf("Stats() after dedup = %d, want 2", w.Stats())
	}

	w.Close()
}

func TestWriter_FlushOnClose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	w.WriteResult(testResult([]string{"example.com"}))

	w.Close()

	data, _ := os.ReadFile(path)
	if !bytes.Contains(data, []byte("example.com")) {
		t.Error("expected flushed data after Close")
	}
}

func TestWriter_CheckDedupLimit_WarnsAtMaxOnce(t *testing.T) {
	w := &Writer{dedup: true, values: make(map[valueKey]struct{}), dedupLimit: 2}
	w.markValue("d:", "a.example")
	w.markValue("d:", "b.example")

	warn := captureStderr(t, func() {
		w.markValue("d:", "c.example")
		w.markValue("d:", "d.example")
	})

	if !w.dedupWarned {
		t.Fatal("expected dedupWarned to be true after limit warning")
	}
	if strings.Count(warn, "deduplication limit reached") != 1 {
		t.Fatalf("expected exactly one dedup warning, got output: %q", warn)
	}
}
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating stderr pipe: %v", err)
	}
	os.Stderr = w

	fn()

	_ = w.Close()
	os.Stderr = old

	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stderr: %v", err)
	}
	_ = r.Close()

	return string(b)
}

func nonEmptyLines(s string) []string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestWriter_JSONMode_SameSerialDifferentIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	w, err := NewWriter(path, true, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}

	r1 := testResult([]string{"example.com"})
	r1.Index = 1
	r2 := testResult([]string{"example.com"})
	r2.Index = 2
	r2.IsPrecert = true

	w.WriteResult(r1)
	w.WriteResult(r2)
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 2 {
		t.Errorf("expected 2 JSON lines for precert and final cert sharing a serial, got %d", len(lines))
	}
}

func TestWriter_AppendKeepsExistingOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")
	if err := os.WriteFile(path, []byte("existing.example.org\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := NewWriter(path, false, "domains", true, true)
	if err != nil {
		t.Fatal(err)
	}
	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	lines := nonEmptyLines(string(data))
	if len(lines) != 2 || lines[0] != "existing.example.org" || lines[1] != "example.com" {
		t.Errorf("unexpected output after append: %v", lines)
	}
}

func TestWriter_AppendCreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")

	w, err := NewWriter(path, false, "domains", true, true)
	if err != nil {
		t.Fatal(err)
	}
	w.WriteResult(testResult([]string{"example.com"}))
	w.Close()

	data, _ := os.ReadFile(path)
	if lines := nonEmptyLines(string(data)); len(lines) != 1 {
		t.Errorf("expected 1 line in new file, got %v", lines)
	}
}

func TestWriter_StatsCountsWrittenLines(t *testing.T) {
	modes := []struct {
		name     string
		fields   string
		jsonMode bool
		want     int // written lines: plain text drops the repeat, certs and JSON keep it
	}{
		{"domains", "domains", false, 2},
		{"certs", "certs", false, 3},
		{"json", "domains", true, 3},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.txt")
			w, err := NewWriter(path, m.jsonMode, m.fields, false, true)
			if err != nil {
				t.Fatal(err)
			}

			first := testResult([]string{"a.example.com"})
			second := testResult([]string{"b.example.com"})
			second.Index = 2
			w.WriteResult(first)
			w.WriteResult(first)
			w.WriteResult(second)

			if got := w.Stats(); got != m.want {
				t.Errorf("Stats() = %d, want %d written lines", got, m.want)
			}
			_ = w.Close()
		})
	}
}

func TestWriter_StatsCountsWrittenLinesAtDedupCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	w.dedupLimit = 0

	captureStderr(t, func() {
		for i := range 3 {
			r := testResult([]string{"h" + strconv.Itoa(i) + ".example.com"})
			r.Index = int64(i)
			w.WriteResult(r)
		}
	})

	if got := w.Stats(); got != 3 {
		t.Errorf("Stats() = %d, want 3 written lines past the dedup cap", got)
	}
	_ = w.Close()
}
func TestWriterSync(t *testing.T) {
	for name, path := range map[string]string{
		"regular file": filepath.Join(t.TempDir(), "out.txt"),
		"device":       os.DevNull,
		"stdout only":  "",
	} {
		t.Run(name, func(t *testing.T) {
			w, err := NewWriter(path, false, "domains", false, true)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			if err := w.Sync(); err != nil {
				t.Errorf("Sync() = %v, want nil", err)
			}
		})
	}
}

func TestWriter_KeepsFirstSyncError(t *testing.T) {
	w, err := NewWriter(filepath.Join(t.TempDir(), "out.txt"), false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	good := w.file
	defer good.Close()

	closed, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()

	w.file = closed
	first := w.Sync()
	if first == nil {
		t.Fatal("Sync() on a closed file = nil, want an error")
	}
	w.file = good

	for name, call := range map[string]func() error{"Sync": w.Sync, "Flush": w.Flush, "Close": w.Close} {
		if err := call(); !errors.Is(err, first) {
			t.Errorf("%s() after a failed sync = %v, want %v", name, err, first)
		}
	}
}

func TestWriter_AppendFinishesPartialLine(t *testing.T) {
	for _, tc := range []struct{ name, existing, want string }{
		{"partial line", "cut.example.o", "cut.example.o\nexample.com\n"},
		{"complete line", "old.example.org\n", "old.example.org\nexample.com\n"},
		{"empty file", "", "example.com\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.txt")
			if err := os.WriteFile(path, []byte(tc.existing), 0o600); err != nil {
				t.Fatal(err)
			}

			stdout := captureStdout(t, func() {
				w, err := NewWriter(path, false, "domains", true, true)
				if err != nil {
					t.Fatal(err)
				}
				w.WriteResult(testResult([]string{"example.com"}))
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
			})

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.want {
				t.Errorf("file = %q, want %q", data, tc.want)
			}
			if stdout != "example.com\n" {
				t.Errorf("stdout = %q, want only the result", stdout)
			}
		})
	}
}

func TestWriter_AppendToDevice(t *testing.T) {
	w, err := NewWriter(os.DevNull, false, "domains", true, true)
	if err != nil {
		t.Fatal(err)
	}
	w.WriteResult(testResult([]string{"example.com"}))
	if err := w.Sync(); err != nil {
		t.Errorf("Sync() = %v, want nil", err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("Close() = %v, want nil", err)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()

	fn()

	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
