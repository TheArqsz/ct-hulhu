package ctlog

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestDoRequestReadsBodyWithAndWithoutLength(t *testing.T) {
	bodies := []int{0, 1, 511, 512, 4096, 1 << 20, maxSizeHint + 1}
	for _, n := range bodies {
		for _, declared := range []bool{true, false} {
			name := strconv.Itoa(n) + "/chunked"
			if declared {
				name = strconv.Itoa(n) + "/length"
			}
			t.Run(name, func(t *testing.T) {
				body := bytes.Repeat([]byte{0xAB}, n)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if declared {
						w.Header().Set("Content-Length", strconv.Itoa(n))
					} else {
						w.(http.Flusher).Flush()
					}
					w.Write(body)
				}))
				t.Cleanup(srv.Close)
				c := NewClient(srv.URL, 5*time.Second, 0)
				got, err := c.doRequest(t.Context(), srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, body) {
					t.Fatalf("read %d bytes, want %d", len(got), n)
				}
			})
		}
	}
}
