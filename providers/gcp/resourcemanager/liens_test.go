package resourcemanager

import (
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

func deleteLien(parent string) *driver.Lien {
	return &driver.Lien{Parent: parent, Restrictions: []string{driver.RestrictionProjectDelete}, Reason: "keep", Origin: "test"}
}

// TestLienBlocksDelete: a project with a lien stays ACTIVE, also after a
// restore, and goes once its last lien is deleted.
func TestLienBlocksDelete(t *testing.T) {
	api, _ := newTestAPI()
	ctx := t.Context()

	p, err := api.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"})
	if err != nil {
		t.Fatal(err)
	}

	byID, err := api.CreateLien(ctx, deleteLien("projects/proj-1"))
	if err != nil {
		t.Fatal(err)
	}

	if byID.Parent != "projects/"+p.Number || !strings.HasPrefix(byID.Name, "liens/p"+p.Number+"-l") || byID.Created.IsZero() {
		t.Errorf("lien = %+v, want the project number in its parent and name", byID)
	}

	byNumber, err := api.CreateLien(ctx, deleteLien("projects/"+p.Number))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := api.DeleteProject(ctx, "proj-1"); cerrors.ReasonOf(err) != driver.ReasonProjectHasLien ||
		!strings.Contains(err.Error(), "by [test]") {
		t.Fatalf("delete with two liens = %v, want reason %s", err, driver.ReasonProjectHasLien)
	}

	opts := config.NewOptions(config.WithClock(config.NewFakeClock(time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC))))
	restored := New(opts, operations.New(opts.Clock, operations.Limits{}))

	seg, err := snapshottest.Take(ctx, api.Mock, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := restored.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	if liens, err := restored.ListLiens(ctx, "projects/proj-1"); err != nil || len(liens) != 2 {
		t.Fatalf("liens after the restore = %+v, %v", liens, err)
	}

	if err := restored.DeleteLien(ctx, byID.Name); err != nil {
		t.Fatal(err)
	}

	if _, err := restored.DeleteProject(ctx, "proj-1"); cerrors.ReasonOf(err) != driver.ReasonProjectHasLien {
		t.Fatalf("delete with one lien left = %v, want reason %s", err, driver.ReasonProjectHasLien)
	}

	if got, _ := restored.GetProject(ctx, "proj-1"); got.State != driver.StateActive {
		t.Errorf("state = %s, want ACTIVE", got.State)
	}

	if err := restored.DeleteLien(ctx, byNumber.Name); err != nil {
		t.Fatal(err)
	}

	if got, err := restored.DeleteProject(ctx, "proj-1"); err != nil || got.State != driver.StateDeleteRequested {
		t.Errorf("delete without a lien = %+v, %v", got, err)
	}

	if _, err := restored.CreateLien(ctx, deleteLien("projects/proj-1")); !cerrors.IsFailedPrecondition(err) {
		t.Errorf("lien on a deleted project = %v, want FailedPrecondition", err)
	}
}

func TestLienValidation(t *testing.T) {
	api, _ := newTestAPI()
	ctx := t.Context()

	if _, err := api.CreateProject(ctx, &driver.CreateProjectInput{ID: "proj-1"}); err != nil {
		t.Fatal(err)
	}

	for name, change := range map[string]func(*driver.Lien){
		"no restriction":      func(l *driver.Lien) { l.Restrictions = nil },
		"unknown restriction": func(l *driver.Lien) { l.Restrictions = []string{"compute.instances.delete"} },
		"long reason":         func(l *driver.Lien) { l.Reason = strings.Repeat("a", maxLienText+1) },
		"long origin":         func(l *driver.Lien) { l.Origin = strings.Repeat("a", maxLienText+1) },
		"no parent":           func(l *driver.Lien) { l.Parent = "" },
		"folder":              func(l *driver.Lien) { l.Parent = "folders/1" },
	} {
		l := deleteLien("projects/proj-1")
		change(l)

		if _, err := api.CreateLien(ctx, l); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}

	if _, err := api.CreateLien(ctx, deleteLien("projects/nobody")); cerrors.ReasonOf(err) != driver.ReasonProjectNotFound {
		t.Errorf("lien on an unknown project = %v", err)
	}

	if _, err := api.CreateLien(ctx, deleteLien("projects/debian-cloud")); !cerrors.IsPermissionDenied(err) {
		t.Errorf("lien on a public image project = %v", err)
	}

	if _, err := api.GetLien(ctx, "liens/none"); !cerrors.IsNotFound(err) {
		t.Errorf("get an unknown lien = %v", err)
	}

	if err := api.DeleteLien(ctx, "liens/none"); !cerrors.IsNotFound(err) {
		t.Errorf("delete an unknown lien = %v", err)
	}
}
