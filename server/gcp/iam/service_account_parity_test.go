package iam_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
)

func newSA(t *testing.T, svc *iamv1.Service, id string) *iamv1.ServiceAccount {
	t.Helper()

	sa, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject, &iamv1.CreateServiceAccountRequest{
		AccountId:      id,
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "disp", Description: "desc"},
	}).Do()
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}

	return sa
}

func TestServiceAccountIDValidation(t *testing.T) {
	svc := newSDKService(t)

	for _, id := range []string{"x", "short", "Bad_ID!!", "1starts-digit", "ends-with-dash-", "UPPERCASE1",
		"this-account-id-is-way-too-long-to-be-valid"} {
		_, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject,
			&iamv1.CreateServiceAccountRequest{AccountId: id}).Do()
		requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

		if _, gerr := svc.Projects.ServiceAccounts.Get(
			"projects/" + testProject + "/serviceAccounts/" + id + "@" + testProject + ".iam.gserviceaccount.com").Do(); gerr == nil {
			t.Errorf("invalid id %q was stored", id)
		}
	}

	for _, id := range []string{"abcdef", "a-b-c-d", "a23456789012345678901234567890"} {
		newSA(t, svc, id)
	}
}

func TestServiceAccountEtagChangesOnPatch(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "etag-sa")

	patched, err := svc.Projects.ServiceAccounts.Patch(sa.Name, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{Description: "new"},
		UpdateMask:     "description",
	}).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if patched.Etag == sa.Etag || patched.DisplayName != "disp" || patched.Description != "new" {
		t.Fatalf("patched = %+v, created etag %s", patched, sa.Etag)
	}

	got, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil || got.Etag != patched.Etag {
		t.Fatalf("get etag %v, want %s (err %v)", got, patched.Etag, err)
	}
}

func TestServiceAccountWildcardProject(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "wild-sa")

	got, err := svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/" + sa.Email).Do()
	if err != nil {
		t.Fatalf("get via wildcard: %v", err)
	}

	if got.ProjectId != testProject || got.Name != sa.Name {
		t.Fatalf("wildcard get = project %q name %q, want %q / %q", got.ProjectId, got.Name, testProject, sa.Name)
	}

	_, err = svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/ghost-sa@" + testProject + ".iam.gserviceaccount.com").Do()
	requireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")

	_, err = svc.Projects.ServiceAccounts.Get("projects/p-other/serviceAccounts/" + sa.Email).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	_, err = svc.Projects.ServiceAccounts.Delete("projects/p-other/serviceAccounts/" + sa.Email).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	keys, err := svc.Projects.ServiceAccounts.Keys.Create("projects/-/serviceAccounts/"+sa.Email,
		&iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil || len(keys.Name) == 0 {
		t.Fatalf("key create via wildcard: %v", err)
	}

	if want := "projects/" + testProject + "/serviceAccounts/" + sa.Email + "/keys/"; keys.Name[:len(want)] != want {
		t.Fatalf("key name %q does not echo the real project", keys.Name)
	}
}

func TestServiceAccountPolicyBlindWriteAndEtagAbort(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "policy-sa")

	set := func(p *iamv1.Policy) (*iamv1.Policy, error) {
		return svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: p}).Do()
	}

	first, err := set(&iamv1.Policy{Bindings: []*iamv1.Binding{{Role: "roles/viewer", Members: []string{"user:a@x.com"}}}})
	if err != nil {
		t.Fatalf("first set: %v", err)
	}

	blind, err := set(&iamv1.Policy{Bindings: []*iamv1.Binding{{Role: "roles/editor", Members: []string{"user:b@x.com"}}}})
	if err != nil {
		t.Fatalf("blind write after a prior set must be accepted: %v", err)
	}

	if blind.Etag == first.Etag {
		t.Fatalf("etag did not change on write: %s", blind.Etag)
	}

	_, err = set(&iamv1.Policy{Etag: first.Etag, Bindings: blind.Bindings})
	requireAPIError(t, err, http.StatusConflict, "ABORTED")

	if _, err = set(&iamv1.Policy{Etag: blind.Etag, Bindings: blind.Bindings}); err != nil {
		t.Fatalf("set with current etag: %v", err)
	}
}

func TestTestIamPermissionsResolvesPredefinedRole(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "perm-sa")

	if _, err := svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: &iamv1.Policy{
		Bindings: []*iamv1.Binding{{Role: "roles/iam.serviceAccountUser", Members: []string{"user:a@x.com"}}},
	}}).Do(); err != nil {
		t.Fatalf("set: %v", err)
	}

	got, err := svc.Projects.ServiceAccounts.TestIamPermissions(sa.Name, &iamv1.TestIamPermissionsRequest{
		Permissions: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete"},
	}).Do()
	if err != nil {
		t.Fatalf("test: %v", err)
	}

	if len(got.Permissions) != 1 || got.Permissions[0] != "iam.serviceAccounts.actAs" {
		t.Fatalf("held = %v, want only actAs", got.Permissions)
	}
}

func TestUndeleteKeepsTombstoneWhenRestoreFails(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "undo-sa")

	if _, err := svc.Projects.ServiceAccounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if _, err := svc.Projects.ServiceAccounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Re-creating the same id makes the restore collide.
	newSA(t, svc, "undo-sa")

	if _, err := svc.Projects.ServiceAccounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err == nil {
		t.Fatal("undelete over a live account succeeded")
	}

	live, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil || live.Disabled {
		t.Fatalf("failed undelete must not disable the live account: %+v, err %v", live, err)
	}

	if _, err = svc.Projects.ServiceAccounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete again: %v", err)
	}

	restored, err := svc.Projects.ServiceAccounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do()
	if err != nil || restored.RestoredAccount == nil {
		t.Fatalf("undelete after the failed attempt: %v", err)
	}
}

func TestUndeleteWindowExpiresAfterRetention(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM, Clock: clock}))

	t.Cleanup(ts.Close)

	svc, err := iamv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	young := newSA(t, svc, "young-sa")
	old := newSA(t, svc, "old-sa")

	if _, err = svc.Projects.ServiceAccounts.Delete(old.Name).Do(); err != nil {
		t.Fatal(err)
	}

	clock.Advance(29 * 24 * time.Hour)

	if _, err = svc.Projects.ServiceAccounts.Delete(young.Name).Do(); err != nil {
		t.Fatal(err)
	}

	clock.Advance(2 * 24 * time.Hour)

	_, err = svc.Projects.ServiceAccounts.Undelete(old.Name, &iamv1.UndeleteServiceAccountRequest{}).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	if _, err = svc.Projects.ServiceAccounts.Undelete(young.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("a 2 day old tombstone must still restore: %v", err)
	}
}
