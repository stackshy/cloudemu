package ec2

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestInstanceAttributesSnapshot restores an instance whose stop protection
// and shutdown behavior were changed.
func TestInstanceAttributesSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	inst, err := src.RunInstances(ctx, defaultConfig(), 1)
	if err != nil {
		t.Fatal(err)
	}

	attrs := map[string]string{attrDisableAPIStop: "true", attrInstanceInitiatedShutdownBehavior: "terminate"}
	for name, value := range attrs {
		if err := src.SetInstanceAttribute(ctx, inst[0].ID, name, value); err != nil {
			t.Fatalf("set %s: %v", name, err)
		}
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	for name, want := range attrs {
		got, err := dst.GetInstanceAttribute(ctx, inst[0].ID, name)
		if err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
}
