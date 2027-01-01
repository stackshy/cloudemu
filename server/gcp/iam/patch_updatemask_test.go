package iam_test

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"google.golang.org/api/googleapi"
	iamv1 "google.golang.org/api/iam/v1"
)

func createMaskRole(t *testing.T, svc *iamv1.Service, parent string) string {
	t.Helper()

	if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "maskRole",
		Role: &iamv1.Role{
			Title:               "before",
			Description:         "desc",
			IncludedPermissions: []string{"compute.instances.get", "compute.instances.list"},
			Stage:               "BETA",
		},
	}).Do(); err != nil {
		t.Fatalf("create role: %v", err)
	}

	return parent + "/roles/maskRole"
}

func requireAPIError(t *testing.T, err error, code int, status string) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("got %v, want HTTP %d %s", err, code, status)
	}
}

func TestRolePatchUpdateMaskTitleKeepsOtherFields(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	got, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "after"}).UpdateMask("title").Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	want := []string{"compute.instances.get", "compute.instances.list"}
	if got.Title != "after" || got.Stage != "BETA" || got.Description != "desc" ||
		!reflect.DeepEqual(got.IncludedPermissions, want) {
		t.Fatalf("patch response lost fields: %+v", got)
	}

	read, err := svc.Projects.Roles.Get(name).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if read.Title != "after" || read.Stage != "BETA" || !reflect.DeepEqual(read.IncludedPermissions, want) {
		t.Fatalf("stored role lost fields: %+v", read)
	}
}

func TestRolePatchUpdateMaskPermissionsAndClear(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	got, err := svc.Projects.Roles.Patch(name,
		&iamv1.Role{IncludedPermissions: []string{"storage.buckets.get"}}).
		UpdateMask("includedPermissions").Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if got.Title != "before" || got.Stage != "BETA" ||
		!reflect.DeepEqual(got.IncludedPermissions, []string{"storage.buckets.get"}) {
		t.Fatalf("unexpected role: %+v", got)
	}

	// A masked field absent from the body is cleared.
	got, err = svc.Projects.Roles.Patch(name, &iamv1.Role{}).UpdateMask("description").Do()
	if err != nil {
		t.Fatalf("patch clear: %v", err)
	}

	if got.Description != "" || got.Title != "before" {
		t.Fatalf("unexpected role after clear: %+v", got)
	}
}

func TestRolePatchEmptyMaskReplacesAll(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	got, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "only", Stage: "GA"}).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if got.Title != "only" || got.Stage != "GA" || len(got.IncludedPermissions) != 0 || got.Description != "" {
		t.Fatalf("empty mask should replace all mutable fields: %+v", got)
	}
}

func TestRolePatchUnknownMaskPath(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	_, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "x"}).UpdateMask("title,bogus").Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	read, gerr := svc.Projects.Roles.Get(name).Do()
	if gerr != nil || read.Title != "before" {
		t.Fatalf("rejected patch must not change the role: %+v, %v", read, gerr)
	}
}

func TestRolePatchEtag(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	first, err := svc.Projects.Roles.Get(name).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	second, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "v2", Etag: first.Etag}).UpdateMask("title").Do()
	if err != nil {
		t.Fatalf("patch with current etag: %v", err)
	}

	if second.Etag == first.Etag {
		t.Fatal("etag must change after an update")
	}

	_, err = svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "v3", Etag: first.Etag}).UpdateMask("title").Do()
	requireAPIError(t, err, http.StatusConflict, "ABORTED")
}

func TestRolePatchDeletedRole(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	if _, err := svc.Projects.Roles.Delete(name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "x"}).UpdateMask("title").Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

func TestOrgRolePatchUpdateMaskKeepsFields(t *testing.T) {
	svc := newSDKService(t)
	org := "organizations/1234"

	if _, err := svc.Organizations.Roles.Create(org, &iamv1.CreateRoleRequest{
		RoleId: "maskOrg",
		Role:   &iamv1.Role{Title: "t", IncludedPermissions: []string{"storage.objects.get"}, Stage: "GA"},
	}).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := svc.Organizations.Roles.Patch(org+"/roles/maskOrg", &iamv1.Role{Title: "t2"}).UpdateMask("title").Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if got.Title != "t2" || got.Stage != "GA" || !reflect.DeepEqual(got.IncludedPermissions, []string{"storage.objects.get"}) {
		t.Fatalf("org role lost fields: %+v", got)
	}
}

func TestServiceAccountPatchUpdateMask(t *testing.T) {
	svc := newSDKService(t)
	parent := "projects/" + testProject

	if _, err := svc.Projects.ServiceAccounts.Create(parent, &iamv1.CreateServiceAccountRequest{
		AccountId:      "mask-sa",
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "dn", Description: "keep me"},
	}).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	res := "projects/-/serviceAccounts/mask-sa@" + testProject + ".iam.gserviceaccount.com"

	got, err := svc.Projects.ServiceAccounts.Patch(res, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "new"},
		UpdateMask:     "displayName",
	}).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if got.DisplayName != "new" || got.Description != "keep me" {
		t.Fatalf("patch lost description: %+v", got)
	}

	read, err := svc.Projects.ServiceAccounts.Get(res).Do()
	if err != nil || read.DisplayName != "new" || read.Description != "keep me" {
		t.Fatalf("stored SA lost description: %+v, %v", read, err)
	}

	_, err = svc.Projects.ServiceAccounts.Patch(res, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "x"},
		UpdateMask:     "email",
	}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
}
