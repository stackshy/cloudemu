package certificatemanager

import (
	"context"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
)

func TestCertificateMapEntryDependencies(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, _, err := m.CreateCertificateMap(ctx, &cmdriver.Config{Project: "p", Location: "global", ID: "m"}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.CreateCertificate(ctx, &cmdriver.Config{
		Project: "p", Location: "global", ID: "c",
		Fields: map[string]json.RawMessage{"managed": json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatal(err)
	}

	certRef := json.RawMessage(`["projects/p/locations/global/certificates/c"]`)
	cfg := &cmdriver.Config{
		Project: "p", Location: "global", ID: "e", Parent: "m",
		Fields: map[string]json.RawMessage{"hostname": json.RawMessage(`"a.com"`), "certificates": certRef},
	}

	res, _, err := m.CreateCertificateMapEntry(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateCertificateMapEntry: %v", err)
	}

	if string(res.Fields["state"]) != `"ACTIVE"` {
		t.Fatalf("state = %s", res.Fields["state"])
	}

	if _, err = m.DeleteCertificateMap(ctx, "p", "global", "m"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete map with entries = %v, want FailedPrecondition", err)
	}

	if _, err = m.DeleteCertificate(ctx, "p", "global", "c"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete referenced cert = %v, want FailedPrecondition", err)
	}

	if _, err = m.DeleteCertificateMapEntry(ctx, "p", "global", "m", "e"); err != nil {
		t.Fatal(err)
	}

	if _, err = m.DeleteCertificate(ctx, "p", "global", "c"); err != nil {
		t.Fatalf("delete cert after entry removed: %v", err)
	}
}
