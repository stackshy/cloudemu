package metastore

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
)

// TestConcurrentPatchService patches two fields of one service while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchService(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	patch := func(field string, n int) *msdriver.Config {
		return &msdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	if _, _, err := m.CreateService(ctx, patch("tier", 0)); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"tier", "network"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchService(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchService: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetService(ctx, "p", "us-central1", "one")
			if err != nil {
				t.Errorf("GetService: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetService(ctx, "p", "us-central1", "one")
	if err != nil {
		t.Fatalf("GetService: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"tier", "network"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
