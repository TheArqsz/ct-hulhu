package ctlog

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const TileWidth = 256

type TiledSource struct {
	*Client
	knownSize atomic.Int64
}

func NewTiledSource(baseURL string, timeout time.Duration, retries int) *TiledSource {
	return &TiledSource{Client: NewClient(baseURL, timeout, retries)}
}

func (s *TiledSource) TreeSize(ctx context.Context) (int64, error) {
	body, err := s.doRequestWithRetry(ctx, s.baseURL+"checkpoint")
	if err != nil {
		return 0, fmt.Errorf("checkpoint: %w", err)
	}

	size, err := parseCheckpointSize(body)
	if err != nil {
		return 0, fmt.Errorf("checkpoint: %w", err)
	}
	s.knownSize.Store(size)
	return size, nil
}

func parseCheckpointSize(body []byte) (int64, error) {
	lines := strings.Split(string(body), "\n")
	if len(lines) < 3 || lines[2] == "" {
		return 0, errors.New("expected origin, tree size and root hash lines")
	}
	size, err := strconv.ParseUint(lines[1], 10, 63)
	if err != nil {
		return 0, fmt.Errorf("invalid tree size %q", lines[1])
	}
	return int64(size), nil
}

func (s *TiledSource) Entries(ctx context.Context, start, end int64) ([]RawEntry, error) {
	if end < start {
		return nil, fmt.Errorf("entries [%d-%d]: empty range", start, end)
	}
	size := s.knownSize.Load()
	if start >= size {
		var err error
		if size, err = s.TreeSize(ctx); err != nil {
			return nil, err
		}
		if start >= size {
			return nil, fmt.Errorf("entries [%d-%d]: beyond tree size %d", start, end, size)
		}
	}

	tile := start / TileWidth
	tileStart := tile * TileWidth
	width := min(int64(TileWidth), size-tileStart)
	last := min(end, tileStart+width-1)

	body, width, err := s.dataTile(ctx, tile, width)
	if err != nil {
		return nil, fmt.Errorf("data tile %d: %w", tile, err)
	}
	entries, err := parseDataTile(body, width)
	if err != nil {
		return nil, fmt.Errorf("data tile %d: %w", tile, err)
	}
	return entries[start-tileStart : last-tileStart+1], nil
}

func (s *TiledSource) dataTile(ctx context.Context, tile, width int64) ([]byte, int64, error) {
	path := "tile/data/" + tilePath(tile)
	if width < TileWidth {
		body, err := s.doRequestWithRetry(ctx, s.baseURL+path+fmt.Sprintf(".p/%d", width))
		if err == nil {
			return body, width, nil
		}
		if statusErr, ok := errors.AsType[*StatusError](err); !ok || statusErr.StatusCode != http.StatusNotFound {
			return nil, 0, err
		}
		width = TileWidth
	}
	body, err := s.doRequestWithRetry(ctx, s.baseURL+path)
	return body, width, err
}

func tilePath(n int64) string {
	digits := strconv.FormatInt(n, 10)
	digits = strings.Repeat("0", (3-len(digits)%3)%3) + digits

	var b strings.Builder
	for i := 0; i < len(digits); i += 3 {
		if i > 0 {
			b.WriteByte('/')
		}
		if i+3 < len(digits) {
			b.WriteByte('x')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

func parseDataTile(body []byte, width int64) ([]RawEntry, error) {
	entries := make([]RawEntry, 0, width)
	rest := body
	for int64(len(entries)) < width {
		if len(rest) == 0 {
			return nil, fmt.Errorf("tile has %d entries, want %d", len(entries), width)
		}
		entry, n, err := parseTileEntry(rest)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", len(entries), err)
		}
		entries = append(entries, entry)
		rest = rest[n:]
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("%d trailing bytes after %d entries", len(rest), width)
	}

	// One allocation holds every leaf: two zero bytes (version and leaf type,
	// which tiles omit) followed by the tile's TimestampedEntry bytes.
	size := 0
	for _, e := range entries {
		size += 2 + len(e.LeafInput)
	}
	leaves := make([]byte, size)
	off := 0
	for i, e := range entries {
		n := 2 + len(e.LeafInput)
		copy(leaves[off+2:off+n], e.LeafInput)
		entries[i].LeafInput = leaves[off : off+n : off+n]
		off += n
	}
	return entries, nil
}

var errTruncated = errors.New("truncated")

type tileCursor struct {
	b   []byte
	pos int
}

func (c *tileCursor) take(n int) ([]byte, error) {
	if len(c.b)-c.pos < n {
		return nil, errTruncated
	}
	out := c.b[c.pos : c.pos+n]
	c.pos += n
	return out, nil
}

func (c *tileCursor) vector(lengthSize int) ([]byte, error) {
	prefix, err := c.take(lengthSize)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, x := range prefix {
		n = n<<8 | int(x)
	}
	return c.take(n)
}

func parseTileEntry(b []byte) (RawEntry, int, error) {
	c := &tileCursor{b: b}
	head, err := c.take(10)
	if err != nil {
		return RawEntry{}, 0, err
	}
	entryType := binary.BigEndian.Uint16(head[8:])

	switch entryType {
	case 0:
		if _, err := c.vector(3); err != nil {
			return RawEntry{}, 0, err
		}
	case 1:
		if _, err := c.take(32); err != nil {
			return RawEntry{}, 0, err
		}
		if _, err := c.vector(3); err != nil {
			return RawEntry{}, 0, err
		}
	default:
		return RawEntry{}, 0, fmt.Errorf("unknown entry type %d", entryType)
	}

	if _, err := c.vector(2); err != nil {
		return RawEntry{}, 0, err
	}
	leafEnd := c.pos

	var extra []byte
	if entryType == 1 {
		preStart := c.pos
		if _, err := c.vector(3); err != nil {
			return RawEntry{}, 0, err
		}
		extra = c.b[preStart:c.pos]
	}

	fingerprints, err := c.vector(2)
	if err != nil {
		return RawEntry{}, 0, err
	}
	if len(fingerprints)%32 != 0 {
		return RawEntry{}, 0, fmt.Errorf("certificate chain length %d is not a multiple of 32", len(fingerprints))
	}

	return RawEntry{LeafInput: b[:leafEnd:leafEnd], ExtraData: extra}, c.pos, nil
}
