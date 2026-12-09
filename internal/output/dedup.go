package output

import (
	"fmt"
	"os"
)

// valueKey is a keyed 128-bit hash of a plain-text value. A collision would hide
// a value. At 10 000 000 values the chance is about 1e-25, so it is ignored.
type valueKey [2]uint64

// markValue records prefix+item and reports whether it was new. Past dedupLimit
// new values are not recorded, so their repeats print again.
func (w *Writer) markValue(prefix, item string) bool {
	var k valueKey
	for i := range w.hashers {
		h := &w.hashers[i]
		h.WriteString(prefix)
		h.WriteString(item)
		k[i] = h.Sum64()
		h.Reset()
	}
	if _, ok := w.values[k]; ok {
		return false
	}
	if len(w.values) >= w.dedupLimit {
		if !w.dedupWarned {
			w.dedupWarned = true
			fmt.Fprintf(os.Stderr, "[WRN] deduplication limit reached (%d entries), duplicates may appear in output\n", w.dedupLimit)
		}
		return true
	}
	w.values[k] = struct{}{}
	return true
}
