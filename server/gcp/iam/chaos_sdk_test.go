package iam_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"google.golang.org/api/googleapi"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
)

// TestChaosWrappedIAMKeepsGCPOperations pins that the GCP-only operations work
// on a provider with the chaos engine in its chain and take injected faults.
func TestChaosWrappedIAMKeepsGCPOperations(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithInterceptors(engine))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM}))
	t.Cleanup(ts.Close)

	svc, err := iamv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	sa := newSA(t, svc, "chaos-sa")
	accounts := svc.Projects.ServiceAccounts

	if _, err = accounts.Patch(sa.Name, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "new"}, UpdateMask: "displayName",
	}).Do(); err != nil {
		t.Fatalf("patch: %v", err)
	}

	if _, err = accounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if _, err = accounts.Enable(sa.Name, &iamv1.EnableServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("enable: %v", err)
	}

	if _, err = accounts.Keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do(); err != nil {
		t.Fatalf("create key: %v", err)
	}

	if _, err = accounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err = accounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("undelete: %v", err)
	}

	checkChaosRole(t, svc)

	engine.Apply(chaos.ServiceOutage("iam", time.Hour))

	if _, err = accounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err == nil {
		t.Fatal("disable succeeded during an outage")
	}
}

func checkChaosRole(t *testing.T, svc *iamv1.Service) {
	t.Helper()

	createProjectRole(t, svc, testProject, "chaosRole", "storage.buckets.get")
	name := "projects/" + testProject + "/roles/chaosRole"

	if _, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "new"}).UpdateMask("title").Do(); err != nil {
		t.Fatalf("patch role: %v", err)
	}

	if _, err := svc.Projects.Roles.Delete(name).Do(); err != nil {
		t.Fatalf("delete role: %v", err)
	}

	if got, err := svc.Projects.Roles.Get(name).Do(); err != nil || !got.Deleted {
		t.Fatalf("get deleted role = %+v, %v", got, err)
	}

	list, err := svc.Projects.Roles.List("projects/" + testProject).Do(googleapi.QueryParameter("showDeleted", "True"))
	if err != nil || len(list.Roles) != 1 {
		t.Fatalf("list showDeleted=True = %+v, %v", list, err)
	}

	if _, err = svc.Projects.Roles.Undelete(name, &iamv1.UndeleteRoleRequest{}).Do(); err != nil {
		t.Fatalf("undelete role: %v", err)
	}
}

// TestChaosWrappedIAMKeepsRequestRules pins that a wrapped backend still
// refuses the requests the provider's rules refuse, before any state changes.
func TestChaosWrappedIAMKeepsRequestRules(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	h := gcpserver.New(gcpserver.Drivers{IAM: cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(engine)).IAM})

	const role = `{"roleId":"wrapped","role":{"title":"r","includedPermissions":["storage.objects.get"]}}`

	for _, body := range []string{role, strings.Replace(role, "wrapped", "second", 1)} {
		if code, out := call(h, http.MethodPost, "/v1/projects/demo/roles", body); code != http.StatusOK {
			t.Fatalf("create role = %d %s", code, out)
		}
	}

	const wrappedSA = "wrapped-sa@demo.iam.gserviceaccount.com"
	if code, out := call(h, http.MethodPost, "/v1/projects/demo/serviceAccounts", `{"accountId":"wrapped-sa"}`); code != http.StatusOK {
		t.Fatalf("create account = %d %s", code, out)
	}

	code, out := call(h, http.MethodGet, "/v1/projects/demo/roles?pageSize=1", "")

	var page struct {
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil || code != http.StatusOK || page.NextPageToken == "" {
		t.Fatalf("list roles = %d %s, %v; want a next page", code, out, err)
	}

	for _, tc := range []struct{ method, path, body, want string }{
		{http.MethodPost, "/v1/projects/Demo/roles", role, "Invalid project ID 'Demo'"},
		{http.MethodPost, "/v1/projects/Demo/serviceAccounts", `{"accountId":"wrapped-sa"}`, "Invalid project ID 'Demo'"},
		{http.MethodPost, "/v1/organizations/acme/roles", role, "Invalid organization ID 'acme'"},
		{http.MethodGet, "/v1/projects/organizations:1/roles", "", "Invalid project ID 'organizations:1'"},
		{http.MethodPost, "/v1/projects/demo/roles", strings.Replace(role, "storage.objects.get", "a.b.c", 1), "Permission a.b.c is not valid."},
		{http.MethodPatch, "/v1/projects/demo/roles/wrapped", `{"includedPermissions":["a.b.c"]}`, "Permission a.b.c is not valid."},
		{http.MethodPost, "/v1/projects/demo/serviceAccounts/" + wrappedSA + ":testIamPermissions", `{"permissions":["storage.*"]}`,
			"Permission storage.* is not valid"},
		{http.MethodGet, "/v1/roles?view=ALL", "", "Invalid value at 'view'"},
		{http.MethodGet, "/v1/roles?pageSize=-1", "", "It must not be negative."},
		{http.MethodGet, "/v1/roles?pageToken=" + url.QueryEscape(page.NextPageToken), "", "all arguments must match"},
	} {
		code, out := call(h, tc.method, tc.path, tc.body)
		if code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") || !strings.Contains(out, tc.want) {
			t.Errorf("%s %s = %d %s, want 400 INVALID_ARGUMENT %q", tc.method, tc.path, code, out, tc.want)
		}
	}
}
