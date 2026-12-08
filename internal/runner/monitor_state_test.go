package runner

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/TheArqsz/ct-hulhu/internal/ctlog"
)

func TestMonitorStatePath(t *testing.T) {
	r := New(&Options{StateDir: "dir"})
	with := r.monitorStatePath("https://ct.example.com/log/")
	if without := r.monitorStatePath("https://ct.example.com/log"); with != without {
		t.Errorf("paths differ: %q, %q", with, without)
	}
	if want := filepath.Join("dir", "ct.example.com_log.monitor.json"); with != want {
		t.Errorf("path = %q, want %q", with, want)
	}
}

func TestMonitorStateRoundTrip(t *testing.T) {
	r := New(&Options{StateDir: filepath.Join(t.TempDir(), "new")})
	const url = "https://ct.example.com/"
	if got, err := r.loadMonitorState(url); got != nil || err != nil {
		t.Fatalf("load of missing state = (%v, %v), want (nil, nil)", got, err)
	}
	want := monitorState{LogURL: url, Tiled: true, Position: 50, Gaps: []ctlog.Range{{Start: 10, End: 20}}}
	if err := r.saveMonitorState(want); err != nil {
		t.Fatal(err)
	}
	got, err := r.loadMonitorState(url)
	if err != nil {
		t.Fatal(err)
	}
	want.Version = monitorStateVersion
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("loaded %+v, want %+v", *got, want)
	}
}

func TestLoadMonitorState_Rejects(t *testing.T) {
	for name, data := range map[string]string{
		"empty":             "",
		"not json":          "{",
		"no version":        `{"position":5}`,
		"future version":    `{"version":2,"position":5}`,
		"negative position": `{"version":1,"position":-1}`,
		"empty range":       `{"version":1,"position":5,"gaps":[{"start":3,"end":3}]}`,
		"range past pos":    `{"version":1,"position":5,"gaps":[{"start":3,"end":6}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := New(&Options{StateDir: t.TempDir()})
			path := r.monitorStatePath("https://ct.example.com/")
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := r.loadMonitorState("https://ct.example.com/")
			if got != nil || err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("load = (%v, %v), want an error naming %s", got, err, path)
			}
		})
	}
}
