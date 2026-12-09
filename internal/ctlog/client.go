package ctlog

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
	retries    int
	limiter    rateLimiter
}

// SetRateLimit caps requests per second to this log, 0 means unlimited.
func (c *Client) SetRateLimit(perSecond int) {
	if perSecond > 0 {
		c.limiter.interval = time.Second / time.Duration(perSecond)
	}
}

func NewClient(baseURL string, timeout time.Duration, retries int) *Client {
	if baseURL != "" && !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = 100
	transport.IdleConnTimeout = 90 * time.Second
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}

	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
		retries: retries,
	}
}

func (c *Client) TreeSize(ctx context.Context) (int64, error) {
	url := c.baseURL + "ct/v1/get-sth"

	body, err := c.doRequestWithRetry(ctx, url)
	if err != nil {
		return 0, fmt.Errorf("get-sth: %w", err)
	}

	var sth STH
	if err := parseJSON(body, &sth, "STH"); err != nil {
		return 0, err
	}
	return sth.TreeSize, nil
}

func (c *Client) Entries(ctx context.Context, start, end int64) ([]RawEntry, error) {
	if end < start {
		return nil, fmt.Errorf("entries [%d-%d]: empty range", start, end)
	}
	url := fmt.Sprintf("%sct/v1/get-entries?start=%d&end=%d", c.baseURL, start, end)

	body, err := c.doRequestWithRetry(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("get-entries [%d-%d]: %w", start, end, err)
	}

	var resp GetEntriesResponse
	if err := parseJSON(body, &resp, fmt.Sprintf("entries [%d-%d]", start, end)); err != nil {
		return nil, err
	}
	// Entries past end would be delivered again by the next batch.
	return resp.Entries[:min(len(resp.Entries), int(end-start+1))], nil
}

func parseJSON(body []byte, target any, subject string) error {
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("parsing %s: %w", subject, err)
	}

	return nil
}

func (c *Client) doRequestWithRetry(ctx context.Context, url string) ([]byte, error) {
	var lastErr error

	for attempt := 0; attempt <= c.retries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, retryDelay(attempt, lastErr)); err != nil {
				return nil, err
			}
		}

		body, err := c.doRequest(ctx, url)
		if err == nil {
			return body, nil
		}
		if isPermanent(err) {
			return nil, err
		}
		lastErr = err
	}

	return nil, fmt.Errorf("all %d retries exhausted: %w", c.retries, lastErr)
}

// backoffUnit scales the exponential backoff; benchmarks shorten it.
var backoffUnit = time.Second

func retryDelay(attempt int, err error) time.Duration {
	backoff := min(time.Duration(1<<uint(attempt-1))*backoffUnit, 30*backoffUnit)
	return max(backoff, retryAfter(err))
}

func retryAfter(err error) time.Duration {
	statusErr, ok := errors.AsType[*StatusError](err)
	if !ok {
		return 0
	}
	return statusErr.RetryAfter
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if secs, err := strconv.Atoi(value); err == nil {
		return max(min(time.Duration(secs), maxRetryAfter/time.Second)*time.Second, 0)
	}
	if t, err := http.ParseTime(value); err == nil {
		return min(max(t.Sub(now), 0), maxRetryAfter)
	}
	return 0
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (l *rateLimiter) reserve(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.interval <= 0 {
		return 0
	}
	slot := now
	if l.next.After(now) {
		slot = l.next
	}
	l.next = slot.Add(l.interval)
	return slot.Sub(now)
}

func (l *rateLimiter) wait(ctx context.Context) error {
	return sleep(ctx, l.reserve(time.Now()))
}

type StatusError struct {
	StatusCode int
	URL        string
	RetryAfter time.Duration
}

// isPermanent reports whether err is a client error that a retry cannot fix.
func isPermanent(err error) bool {
	statusErr, ok := errors.AsType[*StatusError](err)
	return ok && statusErr.StatusCode >= 400 && statusErr.StatusCode < 500 &&
		statusErr.StatusCode != http.StatusTooManyRequests
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.StatusCode, e.URL)
}

const (
	maxRetryAfter   = 60 * time.Second
	maxResponseSize = 64 << 20
	userAgent       = "ct-hulhu (+https://github.com/TheArqsz/ct-hulhu)"
)

func (c *Client) doRequest(ctx context.Context, url string) ([]byte, error) {
	if err := c.limiter.wait(ctx); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		statusErr := &StatusError{StatusCode: resp.StatusCode, URL: url}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			statusErr.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		}
		return nil, statusErr
	}

	return readBody(resp)
}

// maxSizeHint bounds the buffer a declared Content-Length may reserve before
// any body arrives; larger or missing lengths read as io.ReadAll does.
const maxSizeHint = 4 << 20

// readBody sizes the buffer from Content-Length so large tiles are not regrown
// while they are read.
func readBody(resp *http.Response) ([]byte, error) {
	body := io.LimitReader(resp.Body, maxResponseSize)
	n := resp.ContentLength
	if n <= 0 || n > maxSizeHint {
		return io.ReadAll(body)
	}
	var buf bytes.Buffer
	buf.Grow(int(n) + bytes.MinRead)
	_, err := buf.ReadFrom(body)
	return buf.Bytes(), err
}
