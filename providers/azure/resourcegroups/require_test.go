package resourcegroups

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestRequireResourceGroup(t *testing.T) {
	m := New(nil)

	err := m.RequireResourceGroup("sub", "rg")
	if !cerrors.IsNotFound(err) || cerrors.Message(err) != "Resource group 'rg' could not be found." {
		t.Fatalf("missing group: %v", err)
	}

	if _, err := m.CreateOrUpdateResourceGroup(context.Background(), "sub", "rg", map[string]any{"location": "eastus"}); err != nil {
		t.Fatal(err)
	}

	if err := m.RequireResourceGroup("sub", "RG"); err != nil {
		t.Errorf("existing group in another casing: %v", err)
	}
}
