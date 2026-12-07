package ctlog

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
	retries    int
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
	url := fmt.Sprintf("%sct/v1/get-entries?start=%d&end=%d", c.baseURL, start, end)

	body, err := c.doRequestWithRetry(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("get-entries [%d-%d]: %w", start, end, err)
	}

	var resp GetEntriesResponse
	if err := parseJSON(body, &resp, fmt.Sprintf("entries [%d-%d]", start, end)); err != nil {
		return nil, err
	}
	return resp.Entries, nil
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
		if err := waitForRetryBackoff(ctx, attempt); err != nil {
			return nil, err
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

func waitForRetryBackoff(ctx context.Context, attempt int) error {
	if attempt <= 0 {
		return nil
	}

	backoff := time.Duration(1<<uint(attempt-1)) * time.Second
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(backoff):
		return nil
	}
}

type StatusError struct {
	StatusCode int
	URL        string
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
	maxResponseSize = 64 << 20
	userAgent       = "ct-hulhu (+https://github.com/TheArqsz/ct-hulhu)"
)

func (c *Client) doRequest(ctx context.Context, url string) ([]byte, error) {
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
		return nil, &StatusError{StatusCode: resp.StatusCode, URL: url}
	}

	return io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
}
