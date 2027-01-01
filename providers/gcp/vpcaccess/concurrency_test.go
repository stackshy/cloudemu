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
	const writes = 8

	m, ctx := newMock(t), context.Background()
	patch := func(field string, val json.RawMessage) *vpcdriver.Config {
		return &vpcdriver.Config{
			Project: "p", Location: "us-central1", ID: "one",
			Fields: map[string]json.RawMessage{field: val},
		}
	}

	cfg := patch("machineType", json.RawMessage(`"e2-micro"`))
	cfg.Fields["subnet"] = json.RawMessage(`{"name":"sub"}`)
	cfg.Fields["maxInstances"] = json.RawMessage(`3`)

	if _, _, err := m.CreateConnector(ctx, cfg); err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}

	machineTypes := []string{"f1-micro", "e2-standard-4"}

	var wg sync.WaitGroup

	wg.Go(func() {
		for n := range writes {
			mt := machineTypes[n%len(machineTypes)]
			r, _, err := m.PatchConnector(ctx, patch("machineType", json.RawMessage(fmt.Sprintf("%q", mt))), []string{"machineType"})
			if err != nil {
				t.Errorf("PatchConnector machineType: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Go(func() {
		for n := range writes {
			val := json.RawMessage(fmt.Sprintf(`%d`, 3+n))
			r, _, err := m.PatchConnector(ctx, patch("maxInstances", val), []string{"maxInstances"})
			if err != nil {
				t.Errorf("PatchConnector maxInstances: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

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

	wantMT := fmt.Sprintf("%q", machineTypes[(writes-1)%len(machineTypes)])
	if string(got.Fields["machineType"]) != wantMT {
		t.Errorf("machineType = %s, want %s", got.Fields["machineType"], wantMT)
	}

	wantMax := fmt.Sprintf("%d", 3+writes-1)
	if string(got.Fields["maxInstances"]) != wantMax {
		t.Errorf("maxInstances = %s, want %s", got.Fields["maxInstances"], wantMax)
	}
}
