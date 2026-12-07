package loglist

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLogMatchesState(t *testing.T) {
	tests := []struct {
		state  LogState
		filter string
		want   bool
	}{
		{LogState{Usable: &StateInfo{}}, "usable", true},
		{LogState{Usable: &StateInfo{}}, "readonly", false},
		{LogState{Usable: &StateInfo{}}, "all", true},
		{LogState{ReadOnly: &ReadOnlyInfo{}}, "readonly", true},
		{LogState{ReadOnly: &ReadOnlyInfo{}}, "usable", false},
		{LogState{Retired: &StateInfo{}}, "retired", true},
		{LogState{Qualified: &StateInfo{}}, "qualified", true},
		{LogState{}, "usable", false},
		{LogState{}, "all", true},
	}

	for _, tt := range tests {
		log := Log{State: tt.state}
		got := log.MatchesState(tt.filter)
		if got != tt.want {
			t.Errorf("MatchesState(%+v, %q) = %v, want %v", tt.state, tt.filter, got, tt.want)
		}
	}
}

func TestLogCurrentState(t *testing.T) {
	tests := []struct {
		state LogState
		want  string
	}{
		{LogState{Usable: &StateInfo{}}, "usable"},
		{LogState{ReadOnly: &ReadOnlyInfo{}}, "readonly"},
		{LogState{Retired: &StateInfo{}}, "retired"},
		{LogState{Qualified: &StateInfo{}}, "qualified"},
		{LogState{Pending: &StateInfo{}}, "pending"},
		{LogState{Rejected: &StateInfo{}}, "rejected"},
		{LogState{}, "unknown"},
	}

	for _, tt := range tests {
		log := Log{State: tt.state}
		got := log.CurrentState()
		if got != tt.want {
			t.Errorf("CurrentState(%+v) = %q, want %q", tt.state, got, tt.want)
		}
	}
}

func TestLogFullURL(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"ct.googleapis.com/logs/us1/argon2025h1/", "https://ct.googleapis.com/logs/us1/argon2025h1/"},
		{"ct.googleapis.com/logs/us1/argon2025h1", "https://ct.googleapis.com/logs/us1/argon2025h1/"},
	}

	for _, tt := range tests {
		log := Log{URL: tt.url}
		got := log.FullURL()
		if got != tt.want {
			t.Errorf("FullURL(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

func TestFilterLogs(t *testing.T) {
	logList := &LogList{
		Operators: []Operator{
			{
				Name: "Google",
				Logs: []Log{
					{Description: "Argon", State: LogState{Usable: &StateInfo{}}},
					{Description: "Retired", State: LogState{Retired: &StateInfo{}}},
				},
			},
		},
	}

	usable := FilterLogs(logList, "usable")
	if len(usable) != 1 || usable[0].Log.Description != "Argon" {
		t.Errorf("expected 1 usable log (Argon), got %d", len(usable))
	}

	all := FilterLogs(logList, "all")
	if len(all) != 2 {
		t.Errorf("expected 2 logs for 'all', got %d", len(all))
	}

	retired := FilterLogs(logList, "retired")
	if len(retired) != 1 || retired[0].Log.Description != "Retired" {
		t.Errorf("expected 1 retired log, got %d", len(retired))
	}
}

func TestFetch(t *testing.T) {
	const logListJSON = `{
		"version": "3",
		"operators": [{
			"name": "TestOp",
			"email": ["test@example.com"],
			"logs": [{
				"description": "TestLog",
				"log_id": "abc123",
				"url": "ct.example.com/log/",
				"mmd": 86400,
				"state": {"usable": {"timestamp": "2025-01-01T00:00:00Z"}}
			}]
		}]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(logListJSON))
	}))
	defer srv.Close()

	fetcher := NewFetcher(5 * time.Second)
	logList, err := fetcher.Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch error: %v", err)
	}
	if logList.Version != "3" {
		t.Errorf("Version = %q, want '3'", logList.Version)
	}
	if len(logList.Operators) != 1 {
		t.Fatalf("expected 1 operator, got %d", len(logList.Operators))
	}
	if logList.Operators[0].Name != "TestOp" {
		t.Errorf("operator name = %q", logList.Operators[0].Name)
	}
	if len(logList.Operators[0].Logs) != 1 {
		t.Fatalf("expected 1 log, got %d", len(logList.Operators[0].Logs))
	}
	if logList.Operators[0].Logs[0].Description != "TestLog" {
		t.Errorf("log description = %q", logList.Operators[0].Logs[0].Description)
	}
}

func TestFetch_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	fetcher := NewFetcher(5 * time.Second)
	_, err := fetcher.Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for HTTP 500")
	}
}

func TestFetch_InvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	}))
	defer srv.Close()

	fetcher := NewFetcher(5 * time.Second)
	_, err := fetcher.Fetch(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestNewFetcher(t *testing.T) {
	f := NewFetcher(10 * time.Second)
	if f.client == nil {
		t.Fatal("expected non-nil client")
	}
	if f.client.Timeout != 10*time.Second {
		t.Errorf("timeout = %v, want 10s", f.client.Timeout)
	}
}

func TestFilterLogsIncludesTiled(t *testing.T) {
	logList := &LogList{
		Operators: []Operator{
			{
				Name: "Google",
				Logs: []Log{
					{Description: "Argon", State: LogState{Usable: &StateInfo{}}},
				},
				TiledLogs: []TiledLog{
					{Description: "ParcelYard", MonitoringURL: "https://storage.googleapis.com/parcelyard/", State: LogState{Usable: &StateInfo{}}},
					{Description: "Willow", MonitoringURL: "https://mon.example.com/2027h1", State: LogState{Usable: &StateInfo{}}},
					{Description: "Old", MonitoringURL: "https://mon.example.com/old", State: LogState{Retired: &StateInfo{}}},
				},
			},
		},
	}

	usable := FilterLogs(logList, "usable")
	if len(usable) != 3 {
		t.Fatalf("expected 3 usable logs, got %d", len(usable))
	}
	if usable[0].Tiled || usable[0].Type() != "rfc6962" {
		t.Errorf("first log: Tiled=%v Type=%q, want RFC 6962", usable[0].Tiled, usable[0].Type())
	}
	if !usable[1].Tiled || usable[1].Type() != "static" {
		t.Errorf("second log: Tiled=%v Type=%q, want static", usable[1].Tiled, usable[1].Type())
	}
	if got := usable[1].Log.FullURL(); got != "https://storage.googleapis.com/parcelyard/" {
		t.Errorf("tiled FullURL = %q", got)
	}
	if got := usable[2].Log.FullURL(); got != "https://mon.example.com/2027h1/" {
		t.Errorf("tiled FullURL without slash = %q, want trailing slash added", got)
	}
	if usable[2].Log.Description != "Willow" || usable[2].Operator != "Google" {
		t.Errorf("tiled log fields = %+v", usable[2])
	}
}

func TestFetchDecodesTiledLogs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"operators":[{"name":"Let's Encrypt","email":[],"logs":[],"tiled_logs":[{"description":"Willow 2027h1","log_id":"id","key":"k","submission_url":"https://log.example.com/2027h1/","monitoring_url":"https://mon.example.com/2027h1/","mmd":60,"state":{"usable":{"timestamp":"2026-08-31T13:50:00Z"}}}]}]}`)
	}))
	defer srv.Close()

	logList, err := NewFetcher(5*time.Second).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	tiled := logList.Operators[0].TiledLogs
	if len(tiled) != 1 {
		t.Fatalf("got %d tiled logs, want 1", len(tiled))
	}
	if tiled[0].MonitoringURL != "https://mon.example.com/2027h1/" || tiled[0].SubmissionURL != "https://log.example.com/2027h1/" {
		t.Errorf("tiled URLs = %q, %q", tiled[0].MonitoringURL, tiled[0].SubmissionURL)
	}
	if tiled[0].State.Usable == nil {
		t.Error("tiled state not decoded")
	}
}
