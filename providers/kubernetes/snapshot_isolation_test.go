package kubernetes

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	ctx := t.Context()
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	do := func(verb, name, body string) error {
		req := configMapRequest(verb, name, body)
		req.PatchType = "application/merge-patch+json"

		_, err := api.Do(ctx, uid, req)

		return err
	}

	if err := do(VerbCreate, "", `{"metadata":{"name":"a"},"data":{"k":"before"}}`); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, api, func() error {
		return errors.Join(
			do(VerbPatch, "a", `{"data":{"k":"after"}}`),
			do(VerbCreate, "", `{"metadata":{"name":"b"}}`),
			do(VerbDelete, "a", ""),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
