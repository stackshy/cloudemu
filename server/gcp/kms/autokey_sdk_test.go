package kms_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/cloudkms/v1"
	cloudresourcemanager "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func autokeyService(t *testing.T, cloud *gcpprovider.Provider) (*cloudkms.Service, *httptest.Server) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := cloudkms.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc, ts
}

// TestSDKAutokeyConfig sets the Autokey config of a folder, reads it as the
// effective one of a project and reads it back after a snapshot.
func TestSDKAutokeyConfig(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc, ts := autokeyService(t, cloud)

	const folder = "folders/123/autokeyConfig"

	got, err := svc.Folders.GetAutokeyConfig(folder).Do()
	if err != nil || got.Name != folder || got.State != "UNINITIALIZED" || got.KeyProject != "" {
		t.Fatalf("unset config = %+v, %v", got, err)
	}

	set, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "projects/demo"}).
		UpdateMask("keyProject").Do()
	if err != nil || set.KeyProject != "projects/demo" || set.State != "ACTIVE" {
		t.Fatalf("update = %+v, %v", set, err)
	}

	if _, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "demo"}).
		UpdateMask("keyProject").Do(); err == nil {
		t.Error("key project without projects/: no error")
	}

	if _, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "projects/ghost"}).
		UpdateMask("keyProject").Do(); err == nil {
		t.Error("key project that does not exist: no error")
	}

	byNumber := "projects/" + cloud.ResourceManager.NumberForID("demo")
	if _, err := svc.Folders.UpdateAutokeyConfig("folders/7/autokeyConfig",
		&cloudkms.AutokeyConfig{KeyProject: byNumber}).UpdateMask("keyProject").Do(); err != nil {
		t.Errorf("key project by number: %v", err)
	}

	if _, err := svc.Folders.UpdateAutokeyConfig(folder,
		&cloudkms.AutokeyConfig{KeyProjectResolutionMode: "RESOURCE_PROJECT"}).
		UpdateMask("keyProjectResolutionMode").Do(); err == nil {
		t.Error("RESOURCE_PROJECT with a key project: no error")
	}

	crm, err := cloudresourcemanager.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := crm.Projects.Create(&cloudresourcemanager.Project{
		ProjectId: "in-folder", Parent: &cloudresourcemanager.ResourceId{Type: "folder", Id: "123"},
	}).Do(); err != nil {
		t.Fatal(err)
	}

	effective, err := svc.Projects.ShowEffectiveAutokeyConfig("projects/in-folder").Do()
	if err != nil || effective.KeyProject != "projects/demo" {
		t.Errorf("effective = %+v, %v; want the folder's", effective, err)
	} else if effective.Source == nil || effective.Source.Name != folder {
		t.Errorf("effective source = %+v, want %s", effective.Source, folder)
	}

	_, err = svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "projects/demo", Etag: "stale"}).
		UpdateMask("keyProject").Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusConflict {
		t.Errorf("update with a stale etag = %v, want 409", err)
	}

	if _, err := svc.Folders.UpdateAutokeyConfig(folder, &cloudkms.AutokeyConfig{KeyProject: "projects/demo", Etag: set.Etag}).
		UpdateMask("keyProject").Do(); err != nil || set.Etag == "" {
		t.Errorf("update with etag %q: %v", set.Etag, err)
	}

	// The project itself still resolves as a Resource Manager project.
	if p, err := crm.Projects.Get("in-folder").Do(); err != nil || p.ProjectId != "in-folder" {
		t.Errorf("project get = %+v, %v", p, err)
	}

	services, err := cloud.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	saved, err := persisttest.Save(ctx, services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, freshServices, saved); err != nil {
		t.Fatal(err)
	}

	restoredSvc, _ := autokeyService(t, fresh)

	restored, err := restoredSvc.Folders.GetAutokeyConfig(folder).Do()
	if err != nil || restored.KeyProject != "projects/demo" {
		t.Errorf("config after restore = %+v, %v", restored, err)
	}

	if _, err := svc.Projects.GetAutokeyConfig("projects/ghost/autokeyConfig").Do(); err == nil {
		t.Error("config of a missing project: no error")
	}
}
