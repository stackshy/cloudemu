package secretmanager

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Secrets of the same id in two projects stay apart across a restore, and a
// second snapshot equals the first.
func TestSnapshotKeepsProjects(t *testing.T) {
	src := newTestMock()
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")

	for value, ctx := range map[string]context.Context{"a": bg, "b": pb} {
		if _, err := src.CreateSecret(ctx, driver.SecretConfig{Name: "sec1"}, []byte(value)); err != nil {
			t.Fatalf("create %s: %v", value, err)
		}
	}

	if _, err := src.CreateSecret(bg, driver.SecretConfig{Name: "sec2"}, nil); err != nil {
		t.Fatalf("create sec2: %v", err)
	}

	first, err := snapshottest.Take(bg, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(bg, first); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for value, ctx := range map[string]context.Context{"a": bg, "b": pb} {
		if v, err := dst.GetSecretValue(ctx, "sec1", ""); err != nil || string(v.Value) != value {
			t.Errorf("restored sec1 = %+v, %v; want %q", v, err, value)
		}
	}

	if _, err := dst.GetSecret(pb, "sec2"); err == nil {
		t.Error("sec2 of the default project is visible in p-b after the restore")
	}

	second, err := snapshottest.Take(bg, dst, snapshot.Options{})
	if err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}

	if !bytes.Equal(first.State, second.State) {
		t.Fatalf("round trip changed the snapshot:\n%s\n%s", first.State, second.State)
	}
}
