package cloudids

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
)

// TestConcurrentPatchEndpoint patches two fields of one endpoint while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchEndpoint(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	patch := func(field string, n int) *idsdriver.Config {
		return &idsdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	if _, _, err := m.CreateEndpoint(ctx, &idsdriver.Config{
		Project: "p", Location: "us-central1", ID: "one", Fields: rawFields(map[string]string{"severity": "HIGH"}),
	}); err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"description", "severity"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchEndpoint(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchEndpoint: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetEndpoint(ctx, "p", "us-central1", "one")
			if err != nil {
				t.Errorf("GetEndpoint: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetEndpoint(ctx, "p", "us-central1", "one")
	if err != nil {
		t.Fatalf("GetEndpoint: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"description", "severity"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
