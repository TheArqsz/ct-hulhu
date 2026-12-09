package runner

import "testing"

func TestNormalizeLogURL(t *testing.T) {
	configureLogger(true, false, true)
	tests := []struct {
		name, in, want string
	}{
		{"scheme-less", "ct.example.net/logs/a/", "https://ct.example.net/logs/a/"},
		{"https kept", "https://ct.example.net/logs/a", "https://ct.example.net/logs/a"},
		{"http upgraded", "http://ct.example.net/logs/a", "https://ct.example.net/logs/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeLogURL(tt.in); got != tt.want {
				t.Errorf("normalizeLogURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestLogSet_Add(t *testing.T) {
	tests := []struct {
		name      string
		urls      []string
		wantDup   []bool
		wantFirst string
	}{
		{"distinct logs", []string{"https://a.example/", "https://b.example/"}, []bool{false, false}, ""},
		{"trailing slash duplicate", []string{"https://a.example/log/", "https://a.example/log"}, []bool{false, true}, "https://a.example/log/"},
		{"slash on first only", []string{"https://a.example/log", "https://a.example/log/"}, []bool{false, true}, "https://a.example/log"},
		{"repeat", []string{"https://a.example/", "https://a.example/", "https://a.example/"}, []bool{false, true, true}, "https://a.example/"},
		{"different path", []string{"https://a.example/x/", "https://a.example/y/"}, []bool{false, false}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := make(logSet)
			for i, u := range tt.urls {
				first, dup := s.add(u)
				if dup != tt.wantDup[i] {
					t.Fatalf("add(%q) dup = %v, want %v", u, dup, tt.wantDup[i])
				}
				if dup && first != tt.wantFirst {
					t.Errorf("add(%q) first = %q, want %q", u, first, tt.wantFirst)
				}
			}
		})
	}
}
