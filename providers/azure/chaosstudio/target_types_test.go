package chaosstudio

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestTargetTypes(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions())

	all, err := m.ListTargetTypes(ctx, "eastus")
	if err != nil || len(all) == 0 {
		t.Fatalf("list: %v %v", all, err)
	}

	got, err := m.GetTargetType(ctx, "eastus", "microsoft-virtualmachine")
	if err != nil || got.Name != "Microsoft-VirtualMachine" {
		t.Fatalf("get: %+v %v", got, err)
	}

	if _, err := m.GetTargetType(ctx, "eastus", "nope"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing: %v", err)
	}
}
