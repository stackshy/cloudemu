package dataform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/dataform/v1beta1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func configService(t *testing.T, cloud *gcpprovider.Provider) *dataform.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := dataform.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// TestSDKConfig reads and writes a location's Dataform config, which also
// survives a snapshot.
func TestSDKConfig(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := configService(t, cloud)

	const (
		name = "projects/demo/locations/us-central1/config"
		key  = "projects/demo/locations/us-central1/keyRings/r/cryptoKeys/k"
	)

	got, err := svc.Projects.Locations.GetConfig(name).Do()
	if err != nil || got.Name != name || got.DefaultKmsKeyName != "" {
		t.Fatalf("unset config = %+v, %v", got, err)
	}

	if _, err := svc.Projects.Locations.UpdateConfig(name, &dataform.Config{DefaultKmsKeyName: key}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Locations.UpdateConfig(name, &dataform.Config{}).UpdateMask("nope").Do(); err == nil {
		t.Error("unknown update mask: no error")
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

	restored, err := configService(t, fresh).Projects.Locations.GetConfig(name).Do()
	if err != nil || restored.DefaultKmsKeyName != key {
		t.Errorf("config after restore = %+v, %v; want key %s", restored, err, key)
	}

	if _, err := svc.Projects.Locations.GetConfig("projects/ghost/locations/us-central1/config").Do(); err == nil {
		t.Error("config of a missing project: no error")
	}
}

// TestSDKRepository drives paging, nested patches, output only fields and the
// IAM verbs with Google's client.
func TestSDKRepository(t *testing.T) {
	const (
		parent = "projects/demo/locations/us-central1"
		name   = parent + "/repositories/r1"
		key    = parent + "/keyRings/r/cryptoKeys/k"
		folder = parent + "/folders/f"
	)

	svc := configService(t, cloudemu.NewGCP(config.WithGCPProjects("demo")))
	repos := svc.Projects.Locations.Repositories

	for _, id := range []string{"r2", "r1"} {
		_, err := repos.Create(parent, &dataform.Repository{
			KmsKeyName: key, ContainingFolder: folder,
			GitRemoteSettings: &dataform.GitRemoteSettings{Url: "https://git.example.com/a.git"},
		}).RepositoryId(id).Do()
		if err != nil {
			t.Fatal(err)
		}
	}

	page, err := repos.List(parent).PageSize(1).OrderBy("name desc").Do()
	if err != nil || len(page.Repositories) != 1 || page.Repositories[0].Name != parent+"/repositories/r2" {
		t.Fatalf("first page = %+v, %v", page, err)
	}

	page, err = repos.List(parent).PageSize(1).OrderBy("name desc").PageToken(page.NextPageToken).Do()
	if err != nil || len(page.Repositories) != 1 || page.Repositories[0].Name != name || page.NextPageToken != "" {
		t.Fatalf("second page = %+v, %v", page, err)
	}

	got, err := repos.Patch(name, &dataform.Repository{
		GitRemoteSettings: &dataform.GitRemoteSettings{DefaultBranch: "dev"},
	}).UpdateMask("gitRemoteSettings.defaultBranch").Do()
	if err != nil {
		t.Fatal(err)
	}

	git := got.GitRemoteSettings
	if git.Url != "https://git.example.com/a.git" || git.EffectiveDefaultBranch != "dev" {
		t.Errorf("git settings = %+v", git)
	}

	if got.ContainingFolder != folder || got.DataEncryptionState == nil ||
		got.DataEncryptionState.KmsKeyVersionName != key+"/cryptoKeyVersions/1" {
		t.Errorf("repository = %+v", got)
	}

	// What was read can be written back.
	if _, err := repos.Patch(name, got).Do(); err != nil {
		t.Errorf("read-modify-write: %v", err)
	}

	if _, err := repos.Patch(name, &dataform.Repository{}).UpdateMask("*").Do(); apiCode(err) != http.StatusBadRequest {
		t.Errorf("wildcard mask = %v, want 400", err)
	}

	checkRepositoryVerbs(t, repos, name)
}

func checkRepositoryVerbs(t *testing.T, repos *dataform.ProjectsLocationsRepositoriesService, name string) {
	t.Helper()

	_, err := repos.SetIamPolicy(name, &dataform.SetIamPolicyRequest{Policy: &dataform.Policy{
		Bindings: []*dataform.Binding{{Role: "roles/dataform.viewer", Members: []string{"user:a@example.com"}}},
	}}).Do()
	if err != nil {
		t.Fatal(err)
	}

	policy, err := repos.GetIamPolicy(name).Do()
	if err != nil || len(policy.Bindings) != 1 {
		t.Errorf("policy = %+v, %v", policy, err)
	}

	held, err := repos.TestIamPermissions(name, &dataform.TestIamPermissionsRequest{
		Permissions: []string{"dataform.repositories.get"},
	}).Do()
	if err != nil || len(held.Permissions) != 1 {
		t.Errorf("testIamPermissions = %+v, %v", held, err)
	}

	if _, err := repos.FetchHistory(name).Do(); apiCode(err) != http.StatusNotImplemented {
		t.Errorf("fetchHistory = %v, want 501", err)
	}

	if _, err := repos.Commit(name, &dataform.CommitRepositoryChangesRequest{}).Do(); apiCode(err) != http.StatusNotImplemented {
		t.Errorf("commit = %v, want 501", err)
	}

	if _, err := repos.GetIamPolicy(name + "x").Do(); apiCode(err) != http.StatusNotFound {
		t.Errorf("policy of a missing repository = %v, want 404", err)
	}

	// A recreated repository starts without the policy.
	if _, err := repos.Delete(name).Do(); err != nil {
		t.Fatal(err)
	}

	parent, id, _ := strings.Cut(name, "/repositories/")
	if _, err := repos.Create(parent, &dataform.Repository{}).RepositoryId(id).Do(); err != nil {
		t.Fatal(err)
	}

	policy, err = repos.GetIamPolicy(name).Do()
	if err != nil || len(policy.Bindings) != 0 {
		t.Errorf("policy after recreate = %+v, %v", policy, err)
	}
}

func apiCode(err error) int {
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) {
		return 0
	}

	return apiErr.Code
}
