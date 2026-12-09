package output

import (
	"strings"
	"testing"
)

func TestDedupModes(t *testing.T) {
	tests := []struct {
		name     string
		fields   string
		jsonMode bool
		dedup    bool
		want     bool // whether plain-text values are remembered
	}{
		{"domains", "domains", false, true, true},
		{"ips", "ips", false, true, true},
		{"all", "all", false, true, true},
		{"certs keeps no set", "certs", false, true, false},
		{"json keeps no set", "domains", true, true, false},
		{"domains with -nd", "domains", false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, err := NewWriter(t.TempDir()+"/out.txt", tt.jsonMode, tt.fields, false, tt.dedup)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = w.Close() }()
			if w.dedup != tt.want {
				t.Errorf("dedup = %v, want %v", w.dedup, tt.want)
			}
		})
	}
}

func TestMarkValue(t *testing.T) {
	w := &Writer{dedup: true, values: make(map[valueKey]struct{}), dedupLimit: 10}
	if !w.markValue("d:", "example.com") {
		t.Fatal("first value reported as seen")
	}
	if w.markValue("d:", "example.com") {
		t.Fatal("repeat value reported as new")
	}
	if !w.markValue("e:", "example.com") {
		t.Fatal("same text under another prefix reported as seen")
	}
}

func TestMarkValue_PastLimitPrintsRepeats(t *testing.T) {
	tests := []struct {
		name  string
		limit int
		input []string
		want  []bool // markValue results, one per input
	}{
		{"within limit", 3, []string{"a", "b", "a"}, []bool{true, true, false}},
		{"past limit is not remembered", 1, []string{"a", "b", "b"}, []bool{true, true, true}},
		{"limit zero remembers nothing", 0, []string{"a", "a"}, []bool{true, true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &Writer{dedup: true, values: make(map[valueKey]struct{}), dedupLimit: tt.limit}
			var got []bool
			captureStderr(t, func() {
				for _, v := range tt.input {
					got = append(got, w.markValue("d:", v))
				}
			})
			if strings.Join(boolStrings(got), ",") != strings.Join(boolStrings(tt.want), ",") {
				t.Errorf("markValue results = %v, want %v", got, tt.want)
			}
		})
	}
}

func boolStrings(bs []bool) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = map[bool]string{true: "new", false: "seen"}[b]
	}
	return out
}
