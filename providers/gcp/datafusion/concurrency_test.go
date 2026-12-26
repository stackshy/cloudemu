package datafusion

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	dfdriver "github.com/stackshy/cloudemu/v2/services/datafusion/driver"
)

// TestConcurrentPatchInstance patches two fields of one instance while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchInstance(t *testing.T) {
	const writes = 50

	m, ctx := newMock(), context.Background()
	patch := func(field string, n int) *dfdriver.Config {
		return &dfdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	if _, _, err := m.CreateInstance(ctx, patch("description", 0)); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"description", "version"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchInstance(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchInstance: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetInstance(ctx, "p", "us-central1", "one")
			if err != nil {
				t.Errorf("GetInstance: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetInstance(ctx, "p", "us-central1", "one")
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"description", "version"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
