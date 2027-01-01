package cosmosdb

import (
	"math"
	"testing"
)

// TestPageDocsHugePageSize: x-ms-max-item-count near the largest int together
// with a continuation returns the rest of the documents.
func TestPageDocsHugePageSize(t *testing.T) {
	page, next := pageDocs([]any{"a", "b", "c"}, 1, math.MaxInt)
	if len(page) != 2 || next != 0 {
		t.Errorf("pageDocs = %v, %d; want the last two and no continuation", page, next)
	}
}
