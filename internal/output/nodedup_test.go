package output

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWriter_NoDedupPrintsRepeats(t *testing.T) {
	tests := []struct {
		name     string
		fields   string
		jsonMode bool
		perWrite int // lines one testResult produces in this mode
	}{
		{"domains", "domains", false, 2},
		{"ips", "ips", false, 1},
		{"emails", "emails", false, 1},
		{"certs", "certs", false, 1},
		{"all", "all", false, 4},
		{"json", "domains", true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.txt")
			w, err := NewWriter(path, tt.jsonMode, tt.fields, false, false)
			if err != nil {
				t.Fatal(err)
			}
			r := testResult([]string{"example.com", "sub.example.com"})
			stderr := captureStderr(t, func() {
				w.WriteResult(r)
				w.WriteResult(r)
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
			})

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := len(nonEmptyLines(string(data))), 2*tt.perWrite; got != want {
				t.Errorf("got %d lines, want %d", got, want)
			}
			if w.seen != nil {
				t.Errorf("seen map allocated with dedup off")
			}
			if w.Stats() != 2*tt.perWrite {
				t.Errorf("Stats() = %d, want %d", w.Stats(), 2*tt.perWrite)
			}
			if stderr != "" {
				t.Errorf("unexpected stderr %q", stderr)
			}
		})
	}
}

func TestWriter_NoDedupSkipsRepeatsWithinRecord(t *testing.T) {
	r := testResult([]string{"example.com"})
	r.IPs = []string{"1.2.3.4", "1.2.3.4", "5.6.7.8"}
	r.Emails = []string{"a@example.com", "a@example.com"}

	tests := []struct {
		name   string
		fields string
		want   []string
	}{
		{"ips", "ips", []string{"1.2.3.4", "5.6.7.8"}},
		{"emails", "emails", []string{"a@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.txt")
			w, err := NewWriter(path, false, tt.fields, false, false)
			if err != nil {
				t.Fatal(err)
			}
			w.WriteResult(r)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := nonEmptyLines(string(data)); !slices.Equal(got, tt.want) {
				t.Errorf("lines = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWriter_NoDedupSharesRecordAcrossFields(t *testing.T) {
	r := testResult([]string{"1.2.3.4"})
	tests := []struct {
		name   string
		dedup  bool
		fields string
		want   []string
	}{
		{"no dedup all", false, "all", []string{"1.2.3.4", "admin@example.com"}},
		{"dedup all", true, "all", []string{"1.2.3.4", "1.2.3.4", "admin@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.txt")
			w, err := NewWriter(path, false, tt.fields, false, tt.dedup)
			if err != nil {
				t.Fatal(err)
			}
			w.WriteResult(r)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := nonEmptyLines(string(data)); !slices.Equal(got, tt.want) {
				t.Errorf("lines = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWriter_DedupStillOnByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")
	w, err := NewWriter(path, false, "domains", false, true)
	if err != nil {
		t.Fatal(err)
	}
	r := testResult([]string{"example.com"})
	w.WriteResult(r)
	w.WriteResult(r)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := w.Stats(); got != 1 {
		t.Errorf("Stats() = %d, want 1", got)
	}
	if len(w.seen) != 1 {
		t.Errorf("len(seen) = %d, want 1", len(w.seen))
	}
}
