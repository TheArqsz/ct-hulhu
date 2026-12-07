package runner

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TheArqsz/ct-hulhu/internal/loglist"
)

func TestWriteLogTableShowsFullURLLast(t *testing.T) {
	const monitoringURL = "https://storage.googleapis.com/parcelyard2027h1.prod.certificate.transparency.goog/"
	logs := []loglist.LogWithOperator{{
		Log: loglist.Log{
			Description: "Google ParcelYard2027h1",
			URL:         monitoringURL,
			State:       loglist.LogState{Usable: &loglist.StateInfo{}},
		},
		Operator: "Google",
		Tiled:    true,
	}}

	var buf bytes.Buffer
	writeLogTable(&buf, logs)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want header, separator and one row", len(lines))
	}
	if !strings.HasPrefix(lines[0], "STATE") || !strings.HasSuffix(lines[0], "URL") {
		t.Errorf("header = %q, want URL as the last column", lines[0])
	}
	if !strings.HasSuffix(lines[2], monitoringURL) {
		t.Errorf("row = %q, want the full URL at the end", lines[2])
	}
	if !strings.Contains(lines[2], "static") {
		t.Errorf("row = %q, want the log type", lines[2])
	}
}
