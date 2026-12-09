package ctlog

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNewClient_Transport(t *testing.T) {
	client := NewClient("https://ct.example.com", 5*time.Second, 0)
	tr, ok := client.httpClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport", client.httpClient.Transport)
	}
	if tr.Proxy == nil {
		t.Error("Proxy is nil, proxy environment variables are ignored")
	}
	if !tr.ForceAttemptHTTP2 {
		t.Error("ForceAttemptHTTP2 is false")
	}
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Error("TLS minimum version is not TLS 1.2")
	}
}

func TestTreeSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ct/v1/get-sth" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Write([]byte(`{"tree_size":123456,"timestamp":1700000000000}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	size, err := client.TreeSize(context.Background())
	if err != nil {
		t.Fatalf("TreeSize() error: %v", err)
	}
	if size != 123456 {
		t.Errorf("TreeSize = %d, want 123456", size)
	}
}

func TestTreeSize_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	_, err := client.TreeSize(context.Background())
	if err == nil {
		t.Fatal("expected error for HTTP 503")
	}
}

func TestEntries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ct/v1/get-entries" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		start := r.URL.Query().Get("start")
		end := r.URL.Query().Get("end")
		if start != "0" || end != "1" {
			t.Errorf("unexpected params: start=%s end=%s", start, end)
		}
		w.Write([]byte(`{"entries":[{"leaf_input":"dGVzdA==","extra_data":""}]}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	entries, err := client.Entries(context.Background(), 0, 1)
	if err != nil {
		t.Fatalf("Entries() error: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("got %d entries, want 1", len(entries))
	}
	if !bytes.Equal(entries[0].LeafInput, []byte("test")) {
		t.Errorf("LeafInput = %q, want %q", entries[0].LeafInput, "test")
	}
}

func TestDoRequestWithRetry(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"tree_size":100}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 3)
	size, err := client.TreeSize(context.Background())
	if err != nil {
		t.Fatalf("expected success after retries, got: %v", err)
	}
	if size != 100 {
		t.Errorf("TreeSize = %d, want 100", size)
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}

func TestDoRequestWithRetry_AllFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 1)
	_, err := client.TreeSize(context.Background())
	if err == nil {
		t.Fatal("expected error after all retries exhausted")
	}
}

func TestDoRequestWithRetry_ClientErrorNotRetried(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			attempts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				w.WriteHeader(code)
			}))
			defer srv.Close()

			client := NewClient(srv.URL, 5*time.Second, 3)
			_, err := client.TreeSize(context.Background())
			var statusErr *StatusError
			if !errors.As(err, &statusErr) || statusErr.StatusCode != code {
				t.Fatalf("error = %v, want *StatusError with %d", err, code)
			}
			if attempts != 1 {
				t.Errorf("attempts = %d, want 1", attempts)
			}
		})
	}
}

func TestDoRequest_ContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Second)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	client := NewClient(srv.URL, 10*time.Second, 0)
	_, err := client.TreeSize(ctx)
	if err == nil {
		t.Fatal("expected error from cancelled context")
	}
}

func TestNewClient_TrailingSlash(t *testing.T) {
	c1 := NewClient("https://example.com/log", 5*time.Second, 0)
	if c1.baseURL != "https://example.com/log/" {
		t.Errorf("expected trailing slash, got %q", c1.baseURL)
	}

	c2 := NewClient("https://example.com/log/", 5*time.Second, 0)
	if c2.baseURL != "https://example.com/log/" {
		t.Errorf("expected unchanged URL, got %q", c2.baseURL)
	}
}

func TestDoRequest_ResponseSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := make([]byte, 1024)
		for i := range data {
			data[i] = 'A'
		}
		w.Write(data)
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	body, err := client.doRequest(context.Background(), srv.URL+"/test")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(body) != 1024 {
		t.Errorf("body length = %d, want 1024", len(body))
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"seconds", "5", 5 * time.Second},
		{"zero", "0", 0},
		{"negative", "-3", 0},
		{"huge", "99999999999999", maxRetryAfter},
		{"over cap", "120", maxRetryAfter},
		{"http date", now.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second},
		{"far http date", now.Add(time.Hour).Format(http.TimeFormat), maxRetryAfter},
		{"past http date", now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"empty", "", 0},
		{"garbage", "soon", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseRetryAfter(tt.value, now); got != tt.want {
				t.Errorf("parseRetryAfter(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	limited := func(after time.Duration) error {
		return &StatusError{StatusCode: http.StatusTooManyRequests, RetryAfter: after}
	}
	tests := []struct {
		name    string
		attempt int
		err     error
		want    time.Duration
	}{
		{"first retry backoff", 1, errors.New("boom"), time.Second},
		{"third retry backoff", 3, errors.New("boom"), 4 * time.Second},
		{"backoff capped", 7, errors.New("boom"), 30 * time.Second},
		{"retry after beats backoff", 1, limited(10 * time.Second), 10 * time.Second},
		{"backoff beats retry after", 5, limited(5 * time.Second), 16 * time.Second},
		{"wrapped retry after", 1, fmt.Errorf("get-entries [0-9]: all 3 retries exhausted: %w", limited(10*time.Second)), 10 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := retryDelay(tt.attempt, tt.err); got != tt.want {
				t.Errorf("retryDelay(%d) = %v, want %v", tt.attempt, got, tt.want)
			}
		})
	}
}

func TestDoRequest_RetryAfterHeader(t *testing.T) {
	tests := []struct {
		status int
		want   time.Duration
	}{
		{http.StatusTooManyRequests, 7 * time.Second},
		{http.StatusServiceUnavailable, 7 * time.Second},
		{http.StatusInternalServerError, 0},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			client := NewClient(srv.URL, 5*time.Second, 0)
			_, err := client.doRequest(context.Background(), srv.URL)
			statusErr, ok := errors.AsType[*StatusError](err)
			if !ok || statusErr.RetryAfter != tt.want {
				t.Errorf("error = %v, want RetryAfter %v", err, tt.want)
			}
		})
	}
}

func TestDoRequestWithRetry_RetryAfterRespectsContext(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	client := NewClient(srv.URL, 5*time.Second, 3)
	start := time.Now()
	if _, err := client.TreeSize(ctx); err == nil {
		t.Fatal("expected error from cancelled context")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v, want the Retry-After wait to end with the context", elapsed)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
}

func TestRateLimiterReserve(t *testing.T) {
	l := rateLimiter{interval: time.Second}
	now := time.Unix(1000, 0)

	for i, want := range []time.Duration{0, time.Second, 2 * time.Second} {
		if got := l.reserve(now); got != want {
			t.Errorf("reserve #%d = %v, want %v", i, got, want)
		}
	}
	if got := l.reserve(now.Add(time.Minute)); got != 0 {
		t.Errorf("reserve after idle = %v, want 0", got)
	}

	var c Client
	c.SetRateLimit(2_000_000_000)
	if got := c.limiter.reserve(now); got != 0 {
		t.Errorf("huge rate reserve = %v, want 0", got)
	}
	if got := c.limiter.reserve(now); got != 0 {
		t.Errorf("huge rate second reserve = %v, want 0", got)
	}
}

func TestSetRateLimit_WaitRespectsContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tree_size":100}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, 5*time.Second, 0)
	client.SetRateLimit(1)
	if _, err := client.TreeSize(context.Background()); err != nil {
		t.Fatalf("first TreeSize: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := client.TreeSize(ctx); err == nil {
		t.Fatal("expected second TreeSize to stop with the context")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("second TreeSize took %v, want it to stop at the context deadline", elapsed)
	}
}

func TestEntries_DiscardsEntriesPastEnd(t *testing.T) {
	const extra = 3
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var start, end int64
		fmt.Sscanf(r.URL.Query().Get("start")+" "+r.URL.Query().Get("end"), "%d %d", &start, &end)
		var b bytes.Buffer
		b.WriteString(`{"entries":[`)
		for i := range end - start + 1 + extra {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"leaf_input":"%s","extra_data":""}`, base64.StdEncoding.EncodeToString([]byte{byte(start + i)}))
		}
		b.WriteString(`]}`)
		w.Write(b.Bytes())
	}))
	defer srv.Close()

	tests := []struct {
		name       string
		start, end int64
		want       int
	}{
		{"single entry", 7, 7, 1},
		{"range", 10, 19, 10},
		{"from zero", 0, 3, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := NewClient(srv.URL, 5*time.Second, 0)
			entries, err := client.Entries(t.Context(), tt.start, tt.end)
			if err != nil {
				t.Fatalf("Entries() error: %v", err)
			}
			if len(entries) != tt.want {
				t.Errorf("got %d entries, want %d", len(entries), tt.want)
			}
		})
	}
}

func TestEntries_EmptyRangeIsError(t *testing.T) {
	client := NewClient("http://unused.invalid/", 5*time.Second, 0)
	if _, err := client.Entries(t.Context(), 5, 4); err == nil {
		t.Fatal("Entries(5, 4) returned no error")
	}
}
