package vpcaccess

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

// TestConcurrentPatchConnector patches two fields of one connector while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchConnector(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	patch := func(field string, n int) *vpcdriver.Config {
		return &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	cfg := patch("machineType", 0)
	cfg.Fields["subnet"] = json.RawMessage(`{"name":"sub"}`)

	if _, _, err := m.CreateConnector(ctx, cfg); err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"machineType", "maxInstances"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchConnector(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchConnector: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetConnector(ctx, "p", "us-central1", "one")
			if err != nil {
				t.Errorf("GetConnector: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetConnector(ctx, "p", "us-central1", "one")
	if err != nil {
		t.Fatalf("GetConnector: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"machineType", "maxInstances"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
