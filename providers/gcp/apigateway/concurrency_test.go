package apigateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
)

// TestConcurrentPatchGateway patches two fields of one gateway while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchGateway(t *testing.T) {
	const writes = 50

	m, ctx := newMock(), context.Background()
	patch := func(field string, n int) *agdriver.Config {
		return &agdriver.Config{
			Project: project, Location: region, ID: gwID,
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	mustAPI(t, m, apiID)
	mustConfig(t, m, apiID, configID)

	gw := patch("apiConfig", 0)
	gw.Fields["apiConfig"] = json.RawMessage(`"projects/` + project + `/locations/global/apis/` + apiID + `/configs/` + configID + `"`)

	if _, _, err := m.CreateGateway(ctx, gw); err != nil {
		t.Fatalf("CreateGateway: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"displayName", "labels"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchGateway(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchGateway: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetGateway(ctx, project, region, gwID)
			if err != nil {
				t.Errorf("GetGateway: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetGateway(ctx, project, region, gwID)
	if err != nil {
		t.Fatalf("GetGateway: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"displayName", "labels"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
