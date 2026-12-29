package certificatemanager

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
)

// TestConcurrentPatchCertificateMapEntry patches two fields of one map entry while a third
// goroutine reads it and scribbles on what it got. A stored value is never
// written in place and a caller only gets copies, so the race detector must
// stay quiet and neither field may lose its last write.
func TestConcurrentPatchCertificateMapEntry(t *testing.T) {
	const writes = 50

	m, ctx := newMock(t), context.Background()
	patch := func(field string, n int) *cmdriver.Config {
		return &cmdriver.Config{
			Project: "p", Location: "global", Parent: "m", ID: "one",
			Fields: map[string]json.RawMessage{field: json.RawMessage(fmt.Sprintf(`"%d"`, n))},
		}
	}

	if _, _, err := m.CreateCertificateMap(ctx, &cmdriver.Config{Project: "p", Location: "global", ID: "m"}); err != nil {
		t.Fatalf("CreateCertificateMap: %v", err)
	}

	if _, _, err := m.CreateCertificate(ctx, &cmdriver.Config{
		Project: "p", Location: "global", ID: "c",
		Fields: map[string]json.RawMessage{"managed": json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}

	entry := patch("hostname", 0)
	entry.Fields["hostname"] = json.RawMessage(`"a.com"`)
	entry.Fields["certificates"] = json.RawMessage(`["projects/p/locations/global/certificates/c"]`)

	if _, _, err := m.CreateCertificateMapEntry(ctx, entry); err != nil {
		t.Fatalf("CreateCertificateMapEntry: %v", err)
	}

	var wg sync.WaitGroup

	for _, field := range []string{"description", "labels"} {
		wg.Go(func() {
			for n := range writes {
				r, _, err := m.PatchCertificateMapEntry(ctx, patch(field, n), []string{field})
				if err != nil {
					t.Errorf("PatchCertificateMapEntry: %v", err)
					return
				}

				clear(r.Fields)
			}
		})
	}

	wg.Go(func() {
		for range writes {
			r, err := m.GetCertificateMapEntry(ctx, "p", "global", "m", "one")
			if err != nil {
				t.Errorf("GetCertificateMapEntry: %v", err)
				return
			}

			clear(r.Fields)
		}
	})

	wg.Wait()

	got, err := m.GetCertificateMapEntry(ctx, "p", "global", "m", "one")
	if err != nil {
		t.Fatalf("GetCertificateMapEntry: %v", err)
	}

	last := fmt.Sprintf("%q", fmt.Sprint(writes-1))
	for _, field := range []string{"description", "labels"} {
		if string(got.Fields[field]) != last {
			t.Errorf("%s = %s, want %s", field, got.Fields[field], last)
		}
	}
}
