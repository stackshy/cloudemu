package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	wdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

// TestConcurrentPatchWorkflow patches two fields of one workflow while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchWorkflow(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	patch := func(field string, n int) *wdriver.Config {
		return &wdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	if _, _, err := m.CreateWorkflow(ctx, patch("description", 0)); err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"description", "sourceContents"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchWorkflow(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchWorkflow: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetWorkflow(ctx, "p", "us-central1", "one")
			if err != nil {
				t.Errorf("GetWorkflow: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetWorkflow(ctx, "p", "us-central1", "one")
	if err != nil {
		t.Fatalf("GetWorkflow: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"description", "sourceContents"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
