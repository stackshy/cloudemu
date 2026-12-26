package iam_test

import (
	"context"
	"net/http/httptest"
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
