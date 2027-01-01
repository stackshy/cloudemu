package kms

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func TestAutokeyEtag(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	unset, err := m.GetAutokeyConfig(ctx, "folders/1")
	if err != nil || unset.Etag == "" {
		t.Fatalf("unset = %+v, %v; want an etag", unset, err)
	}

	in := &driver.GCPAutokeyConfig{Parent: "folders/1", KeyProject: "projects/keys", Etag: unset.Etag}

	set, err := m.UpdateAutokeyConfig(ctx, in, []string{"keyProject"})
	if err != nil || set.Etag == "" || set.Etag == unset.Etag {
		t.Fatalf("update = %+v, %v; want a new etag", set, err)
	}

	in.KeyProject = "projects/other"
	if _, err := m.UpdateAutokeyConfig(ctx, in, []string{"keyProject"}); cerrors.GetCode(err) != cerrors.Aborted {
		t.Errorf("stale etag = %v, want Aborted", err)
	}

	if got, _ := m.GetAutokeyConfig(ctx, "folders/1"); got != set {
		t.Errorf("after a stale update = %+v, want %+v", got, set)
	}
}

func TestAutokeyKeyProjectForm(t *testing.T) {
	m := New(config.NewOptions())

	for _, bad := range []string{"projects/", "projects/a/extra", "keys"} {
		_, err := m.UpdateAutokeyConfig(t.Context(),
			&driver.GCPAutokeyConfig{Parent: "folders/1", KeyProject: bad}, []string{"keyProject"})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("key project %q = %v, want InvalidArgument", bad, err)
		}
	}
}

func TestEffectiveAutokeyOfAnUpperFolder(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())
	m.SetAncestry(func(context.Context, string) ([]crmdriver.ResourceID, error) {
		return []crmdriver.ResourceID{{Type: "project", ID: "p"}, {Type: "folder", ID: "child"}, {Type: "folder", ID: "root"}}, nil
	})

	if _, err := m.UpdateAutokeyConfig(ctx, &driver.GCPAutokeyConfig{Parent: "folders/root", KeyProject: "projects/keys"},
		[]string{"keyProject"}); err != nil {
		t.Fatal(err)
	}

	got, err := m.EffectiveAutokeyConfig(ctx, "projects/p")
	if err != nil || got.Parent != "folders/root" || got.KeyProject != "projects/keys" {
		t.Errorf("effective = %+v, %v; want the root folder's", got, err)
	}
}
