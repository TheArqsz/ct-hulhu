package output

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

// maxDedup bounds the set of remembered plain-text values, about 45 bytes each.
const maxDedup = 10_000_000

type Writer struct {
	mu          sync.Mutex
	bw          *bufio.Writer
	file        *os.File
	jsonMode    bool
	fields      string
	dedup       bool // remember plain-text values in values
	values      map[valueKey]struct{}
	dedupLimit  int
	dedupWarned bool
	hashers     [2]maphash.Hash
	record      map[string]struct{} // values printed for the current result, only without dedup
	written     int
	err         error // first failed flush or sync
}

// NewWriter returns a writer for the given output mode. Only plain-text values
// are deduplicated: JSON and certs entries reach the writer once, so they need
// no set. With dedup false, a value that repeats across results is printed again.
func NewWriter(outputPath string, jsonMode bool, fields string, appendOutput, dedup bool) (*Writer, error) {
	w := &Writer{
		jsonMode: jsonMode,
		fields:   fields,
	}
	if dedup && !jsonMode && fields != "certs" {
		w.dedup = true
		w.values = make(map[valueKey]struct{})
		w.dedupLimit = maxDedup
	} else {
		w.record = make(map[string]struct{})
	}

	if outputPath != "" {
		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if appendOutput {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		f, err := os.OpenFile(outputPath, flag, 0o666)
		if err != nil {
			return nil, fmt.Errorf("creating output file: %w", err)
		}
		if appendOutput {
			if err := finishLine(f, outputPath); err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("appending to output file: %w", err)
			}
		}
		w.bw = bufio.NewWriter(io.MultiWriter(f, os.Stdout))
		w.file = f
	} else {
		w.bw = bufio.NewWriter(os.Stdout)
	}

	return w, nil
}

// finishLine ends a line cut off by a crash. Only regular files are read, as
// opening a FIFO could block, and an unreadable file is appended to as it is.
func finishLine(f *os.File, path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil
	}
	r, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = r.Close() }()

	last := make([]byte, 1)
	if _, err := r.ReadAt(last, info.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.WriteString("\n")
	return err
}

func (w *Writer) WriteResult(result *ctlog.CertResult) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.jsonMode {
		w.writeJSON(result)
		return
	}
	if !w.dedup {
		clear(w.record)
	}

	switch w.fields {
	case "domains":
		w.writeDomains(result)
	case "ips":
		w.writeIPs(result)
	case "emails":
		w.writeEmails(result)
	case "certs":
		w.writeCertLine(result)
	case "all":
		w.writeDomains(result)
		w.writeIPs(result)
		w.writeEmails(result)
	default:
		w.writeDomains(result)
	}
}

func (w *Writer) writeUnique(prefix string, items []string, sanitize bool) {
	for _, item := range items {
		if w.dedup {
			if !w.markValue(prefix, item) {
				continue
			}
			if sanitize {
				item = Sanitize(item)
			}
		} else {
			if sanitize {
				item = Sanitize(item)
			}
			if _, dup := w.record[item]; dup {
				continue
			}
			w.record[item] = struct{}{}
		}
		fmt.Fprintln(w.bw, item)
		w.written++
	}
}

func (w *Writer) writeDomains(result *ctlog.CertResult) {
	domains := result.Domains
	if result.MatchedDomains != nil {
		domains = result.MatchedDomains
	}
	w.writeUnique("d:", domains, true)
}
func (w *Writer) writeIPs(result *ctlog.CertResult)    { w.writeUnique("i:", result.IPs, false) }
func (w *Writer) writeEmails(result *ctlog.CertResult) { w.writeUnique("e:", result.Emails, true) }

func (w *Writer) writeCertLine(result *ctlog.CertResult) {
	domains := Sanitize(strings.Join(result.Domains, ","))
	fmt.Fprintf(w.bw, "[%s] %s issuer=%s domains=%s\n",
		result.NotAfter.Format("2006-01-02"),
		Sanitize(result.CommonName),
		Sanitize(result.Issuer),
		domains,
	)
	w.written++
}

type JSONResult struct {
	Domains    []string `json:"domains,omitempty"`
	IPs        []string `json:"ips,omitempty"`
	Emails     []string `json:"emails,omitempty"`
	CommonName string   `json:"cn,omitempty"`
	Issuer     string   `json:"issuer,omitempty"`
	NotBefore  string   `json:"not_before,omitempty"`
	NotAfter   string   `json:"not_after,omitempty"`
	Serial     string   `json:"serial,omitempty"`
	IsPrecert  bool     `json:"is_precert"`
	LogURL     string   `json:"log_url,omitempty"`
	Index      int64    `json:"index"`
}

func (w *Writer) writeJSON(result *ctlog.CertResult) {
	jr := JSONResult{
		Domains:    sanitizeSlice(result.Domains),
		IPs:        result.IPs,
		Emails:     sanitizeSlice(result.Emails),
		CommonName: Sanitize(result.CommonName),
		Issuer:     Sanitize(result.Issuer),
		NotBefore:  result.NotBefore.Format("2006-01-02T15:04:05Z"),
		NotAfter:   result.NotAfter.Format("2006-01-02T15:04:05Z"),
		Serial:     result.Serial,
		IsPrecert:  result.IsPrecert,
		LogURL:     result.LogURL,
		Index:      result.Index,
	}

	data, err := json.Marshal(jr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERR] json marshal: %v\n", err)
		return
	}
	_, _ = w.bw.Write(data)
	_ = w.bw.WriteByte('\n')
	w.written++
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.flush(); err != nil {
		return err
	}
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}

func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flush()
}

func (w *Writer) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.flush(); err != nil {
		return err
	}
	w.err = w.syncFile()
	return w.err
}

func (w *Writer) flush() error {
	if w.err == nil {
		w.err = w.bw.Flush()
	}
	return w.err
}

func (w *Writer) syncFile() error {
	if w.file == nil {
		return nil
	}
	info, err := w.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return w.file.Sync()
}

func (w *Writer) Stats() (total int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written
}

func sanitizeSlice(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = Sanitize(s)
	}
	return out
}

func isUnsafeRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

func Sanitize(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, isUnsafeRune) {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == 0x1b { // ESC
			i++
			if i >= len(s) {
				continue
			}
			switch s[i] {
			case '[': // CSI
				i++
				for i < len(s) && s[i] >= 0x20 && s[i] <= 0x3f {
					i++
				}
				if i < len(s) {
					i++
				}
			case ']': // OSC
				i++
				for i < len(s) && s[i] != 0x07 {
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				if i < len(s) && s[i] == 0x07 {
					i++
				}
			case 'P', 'X', '^', '_': // DCS, SOS, PM, APC
				i++
				for i < len(s) {
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || isUnsafeRune(r) {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}
