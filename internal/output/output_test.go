package output

import (
	"testing"
	"unicode/utf8"
)

func TestSanitize(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"clean string", "example.com", "example.com"},
		{"strips ESC CSI clear screen", "\x1b[2Jexample.com", "example.com"},
		{"strips ESC CSI color", "\x1b[31mred\x1b[0m", "red"},
		{"strips null bytes", "example\x00.com", "example.com"},
		{"strips bell", "\x07example.com", "example.com"},
		{"strips DEL", "example\x7f.com", "example.com"},
		{"strips bare ESC", "\x1bexample.com", "example.com"},
		{"strips OSC title BEL", "\x1b]0;evil title\x07example.com", "example.com"},
		{"strips OSC title ST", "\x1b]0;evil title\x1b\\example.com", "example.com"},
		{"strips mixed control chars", "\x01\x02\x03hello\x04", "hello"},
		{"strips DCS sequence", "\x1bPpayload\x1b\\example.com", "example.com"},
		{"strips APC sequence", "\x1b_appdata\x1b\\example.com", "example.com"},
		{"strips PM sequence", "\x1b^private\x1b\\example.com", "example.com"},
		{"strips SOS sequence", "\x1bXstring\x1b\\example.com", "example.com"},
		{"strips ESC from SS2", "\x1bNGexample.com", "NGexample.com"},
		{"strips ESC from SS3", "\x1bOPexample.com", "OPexample.com"},
		{"empty string", "", ""},
		{"unicode preserved", "münchen.de", "münchen.de"},
		{"non-latin text preserved", "Zażółć 域名.中国", "Zażółć 域名.中国"},
		{"replacement char preserved", "a\uFFFDb", "a\uFFFDb"},
		{"strips C1 control in clean-looking string", "a\u0085b", "ab"},
		{"strips C1 control after C0 control", "\x01a\u009bb", "ab"},
		{"strips invalid UTF-8", "a\xffb", "ab"},
		{"strips ALM bidi control", "a\u061cb", "ab"},
		{"strips LRM bidi control", "a\u200eb", "ab"},
		{"strips RLM bidi control", "a\u200fb", "ab"},
		{"strips LRE bidi control", "a\u202ab", "ab"},
		{"strips RLO bidi control", "a\u202eb", "ab"},
		{"strips LRI bidi control", "a\u2066b", "ab"},
		{"strips PDI bidi control", "a\u2069b", "ab"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Sanitize(tt.input)
			if got != tt.want {
				t.Errorf("Sanitize(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func FuzzSanitize(f *testing.F) {
	for _, s := range []string{"example.com", "\x1b[31mred\x1b[0m", "\x1b]0;title\x07example.com", "a\u202eb", "a\xffb", "münchen.de"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Sanitize(s)
		if !utf8.ValidString(got) {
			t.Fatalf("Sanitize(%q) = %q is not valid UTF-8", s, got)
		}
		for _, r := range got {
			if isUnsafeRune(r) {
				t.Fatalf("Sanitize(%q) = %q contains unsafe rune %U", s, got, r)
			}
		}
	})
}
