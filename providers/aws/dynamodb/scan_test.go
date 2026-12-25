package dynamodb

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// TestScanPage reads page 2 of a 100,000-item scan: the page seeks to the
// start key and visits the page's items plus the one that tells it a page
// follows.
func TestScanPage(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	createTestTable(m, "big")
	putItems(t, m, "big", bigTableItems, func(i int) map[string]any {
		return map[string]any{"pk": fmt.Sprintf("p%06d", i), "sk": expr.Number("1")}
	})

	const limit = 25

	first, err := m.Scan(ctx, driver.ScanInput{Table: "big", Limit: limit})
	requireNoError(t, err)

	if first.LastEvaluatedKey == nil {
		t.Fatal("page 1 of a large scan has no LastEvaluatedKey")
	}

	td := m.tables["big"]
	idx := &countingIndex{orderIndex: td.order}

	page, err := m.scan(td, idx, &driver.ScanInput{Table: "big", Limit: limit, ExclusiveStartKey: first.LastEvaluatedKey})
	requireNoError(t, err)

	if len(page.Items) != limit || idx.visited > limit+1 {
		t.Fatalf("page 2 returned %d items and visited %d entries, want %d and at most %d", len(page.Items), idx.visited, limit, limit+1)
	}

	if got := page.Items[0]["pk"]; got != fmt.Sprintf("p%06d", limit) {
		t.Fatalf("page 2 starts at %v, want p%06d", got, limit)
	}
}

// TestScanPageKeepsPlace deletes the last item of a page: the next page
// starts right after it. Parallel segments still cover every item once.
func TestScanPageKeepsPlace(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	createTestTable(m, "t")
	putItems(t, m, "t", 20, func(i int) map[string]any {
		return map[string]any{"pk": fmt.Sprintf("p%02d", i), "sk": expr.Number("1")}
	})

	first, err := m.Scan(ctx, driver.ScanInput{Table: "t", Limit: 5})
	requireNoError(t, err)

	requireNoError(t, m.DeleteItem(ctx, "t", first.LastEvaluatedKey))

	next, err := m.Scan(ctx, driver.ScanInput{Table: "t", Limit: 5, ExclusiveStartKey: first.LastEvaluatedKey})
	requireNoError(t, err)

	if got := next.Items[0]["pk"]; got != "p05" {
		t.Fatalf("after deleting the start key's item the scan went on at %v, want p05", got)
	}

	seen := map[string]int{}

	for seg := range int32(3) {
		in := driver.ScanInput{Table: "t", Limit: 2, Segment: &seg, TotalSegments: ptr(int32(3))}

		for range 100 {
			page, err := m.Scan(ctx, in)
			requireNoError(t, err)

			for _, it := range page.Items {
				seen[fmt.Sprint(it["pk"])]++
			}

			if page.LastEvaluatedKey == nil {
				break
			}

			in.ExclusiveStartKey = page.LastEvaluatedKey
		}
	}

	if len(seen) != 19 {
		t.Fatalf("segments saw %d items, want 19", len(seen))
	}

	for pk, n := range seen {
		if n != 1 {
			t.Fatalf("segments returned %s %d times", pk, n)
		}
	}
}

func ptr[T any](v T) *T { return &v }
