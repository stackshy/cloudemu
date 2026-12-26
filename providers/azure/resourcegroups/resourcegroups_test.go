package resourcegroups

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

func TestStoreIsCaseInsensitiveAndCopies(t *testing.T) {
	m := New(nil)

	if m.Put("SUB", "MyRG", map[string]any{"name": "MyRG", "tags": map[string]any{"env": "dev"}}) {
		t.Fatal("first Put reported an existing group")
	}

	if !m.Put("sub", "myrg", map[string]any{"name": "MyRG", "tags": map[string]any{"env": "prod"}}) {
		t.Fatal("second Put did not report the existing group")
	}

	m.Put("sub", "alpha", map[string]any{"name": "alpha"})
	m.Put("other", "beta", map[string]any{"name": "beta"})

	got, ok := m.Get("Sub", "MYRG")
	if !ok {
		t.Fatal("Get missed a case-different lookup")
	}

	got["tags"].(map[string]any)["env"] = "mutated"

	again, _ := m.Get("sub", "myrg")
	if env := again["tags"].(map[string]any)["env"]; env != "prod" {
		t.Fatalf("stored tags env = %v, want prod (Get must return a copy)", env)
	}

	list := m.List("SUB")
	if len(list) != 2 || list[0]["name"] != "alpha" || list[1]["name"] != "MyRG" {
		t.Fatalf("List(sub) = %v, want [alpha MyRG]", list)
	}

	purge := func(context.Context) error { return nil }
	_, first := m.DeleteResourceGroup(t.Context(), "sub", "MYRG", purge)
	_, second := m.DeleteResourceGroup(t.Context(), "sub", "myrg", purge)

	if first != nil || !cerrors.IsNotFound(second) || m.Exists("sub", "myrg") {
		t.Fatal("DeleteResourceGroup did not remove the group exactly once")
	}
}

// TestUpdateResourceGroup replaces only the members it is given.
func TestUpdateResourceGroup(t *testing.T) {
	m := New(nil)

	if _, err := m.UpdateResourceGroup(t.Context(), "sub", "rg", nil); !cerrors.IsNotFound(err) {
		t.Fatalf("update of a missing group err = %v, want NotFound", err)
	}

	m.Put("sub", "rg", map[string]any{"name": "rg", "location": "eastus", "tags": map[string]any{"a": "1"}})

	got, err := m.UpdateResourceGroup(t.Context(), "SUB", "RG", map[string]any{"tags": map[string]any{"b": "2"}})
	if err != nil || got["location"] != "eastus" {
		t.Fatalf("UpdateResourceGroup = %v, %v", got, err)
	}

	stored, err := m.GetResourceGroup(t.Context(), "sub", "rg")
	if err != nil {
		t.Fatal(err)
	}

	if tags := stored["tags"].(map[string]any); len(tags) != 1 || tags["b"] != "2" {
		t.Fatalf("stored tags = %v, want only b", tags)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := New(nil)
	src.Put("sub", "rg1", map[string]any{"name": "rg1", "location": "westeurope"})

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(nil)
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got, ok := dst.Get("sub", "rg1")
	if !ok || got["location"] != "westeurope" {
		t.Fatalf("restored group = %v, %v", got, ok)
	}
}
