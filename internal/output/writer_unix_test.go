//go:build unix

package output

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriter_AppendToFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	read := make(chan string, 1)
	go func() {
		f, err := os.Open(path)
		if err != nil {
			read <- err.Error()
			return
		}
		defer f.Close()
		b, _ := io.ReadAll(f)
		read <- string(b)
	}()

	captureStdout(t, func() {
		w, err := NewWriter(path, false, "domains", true, true)
		if err != nil {
			t.Fatal(err)
		}
		w.WriteResult(testResult([]string{"example.com"}))
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	})

	if got := <-read; got != "example.com\n" {
		t.Errorf("read %q from the FIFO", got)
	}
}
