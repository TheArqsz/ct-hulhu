package ctlog

import (
	"bytes"
	"testing"
)

// Every rebuilt leaf must equal the MerkleTreeLeaf prefix the log hashed: two
// zero bytes (version, leaf type) followed by the tile's TimestampedEntry.
func TestParseDataTileLeavesMatchLog(t *testing.T) {
	boundary := testEntries(TileWidth)
	boundary[TileWidth-1] = testEntry{ts: 1, signed: []byte("last"), chain: 0, precert: true, preCert: []byte("pre")}
	noExt := testEntries(5)
	for i := range noExt {
		noExt[i].ext = nil
		noExt[i].chain = 0
	}
	cases := []struct {
		name    string
		entries []testEntry
	}{
		{"mixed", testEntries(TileWidth)},
		{"partial", testEntries(40)},
		{"empty extensions and chains", noExt},
		{"precert at tile boundary", boundary},
		{"large payloads", benchTileEntries(3)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := tileOf(tc.entries)
			got, err := parseDataTile(body, int64(len(tc.entries)))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.entries) {
				t.Fatalf("got %d entries, want %d", len(got), len(tc.entries))
			}
			for i, e := range tc.entries {
				if !bytes.Equal(got[i].LeafInput, e.leaf()) {
					t.Errorf("entry %d leaf = %x, want %x", i, got[i].LeafInput, e.leaf())
				}
				if !bytes.Equal(got[i].ExtraData, e.extra()) {
					t.Errorf("entry %d extra = %x, want %x", i, got[i].ExtraData, e.extra())
				}
				if cap(got[i].LeafInput) != len(got[i].LeafInput) {
					t.Errorf("entry %d leaf cap %d exceeds len %d", i, cap(got[i].LeafInput), len(got[i].LeafInput))
				}
			}
		})
	}
}
