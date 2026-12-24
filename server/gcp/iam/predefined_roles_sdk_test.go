package iam_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

func TestPredefinedRoleGet(t *testing.T) {
	svc := newSDKService(t)

	got, err := svc.Roles.Get("roles/storage.objectViewer").Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if got.Name != "roles/storage.objectViewer" || got.Title == "" || got.Stage != "GA" ||
		!slices.Contains(got.IncludedPermissions, "storage.objects.get") {
		t.Fatalf("role = %+v", got)
	}

	_, err = svc.Roles.Get("roles/nope.nothing").Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")
}

func TestPredefinedRoleListViewAndPaging(t *testing.T) {
	svc := newSDKService(t)

	basic, err := svc.Roles.List().PageSize(5).Do()
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(basic.Roles) != 5 || basic.NextPageToken == "" {
		t.Fatalf("page 1 = %d roles, token %q", len(basic.Roles), basic.NextPageToken)
	}

	for _, r := range basic.Roles {
		if len(r.IncludedPermissions) != 0 || !strings.HasPrefix(r.Name, "roles/") {
			t.Fatalf("BASIC role carries permissions or a bad name: %+v", r)
		}
	}

	seen := map[string]bool{}

	err = svc.Roles.List().PageSize(7).View("FULL").Pages(context.Background(), func(p *iamv1.ListRolesResponse) error {
		for _, r := range p.Roles {
			if seen[r.Name] || len(r.IncludedPermissions) == 0 {
				t.Errorf("duplicate or empty FULL role %s", r.Name)
			}

			seen[r.Name] = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("pages: %v", err)
	}

	for _, want := range []string{"roles/owner", "roles/editor", "roles/viewer", "roles/iam.serviceAccountUser"} {
		if !seen[want] {
			t.Errorf("catalog is missing %s", want)
		}
	}
}

func TestQueryGrantableRolesIncludesCustomRoles(t *testing.T) {
	svc := newSDKService(t)
	createMaskRole(t, svc, "projects/"+testProject)

	res, err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{
		FullResourceName: "//cloudresourcemanager.googleapis.com/projects/" + testProject,
		PageSize:         2000,
	}).Do()
	if err != nil {
		t.Fatalf("queryGrantableRoles: %v", err)
	}

	names := map[string]bool{}
	for _, r := range res.Roles {
		names[r.Name] = true
	}

	if !names["roles/viewer"] || !names["projects/"+testProject+"/roles/maskRole"] {
		t.Fatalf("grantable roles = %v", names)
	}

	other, err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{
		FullResourceName: "//cloudresourcemanager.googleapis.com/projects/someone-else",
	}).Do()
	if err != nil {
		t.Fatalf("queryGrantableRoles other: %v", err)
	}

	for _, r := range other.Roles {
		if strings.HasPrefix(r.Name, "projects/") {
			t.Fatalf("custom role of another project leaked: %s", r.Name)
		}
	}

	_, err = svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
}

func TestQueryTestablePermissions(t *testing.T) {
	svc := newSDKService(t)
	req := &iamv1.QueryTestablePermissionsRequest{
		FullResourceName: "//cloudresourcemanager.googleapis.com/projects/" + testProject,
		PageSize:         10,
	}

	first, err := svc.Permissions.QueryTestablePermissions(req).Do()
	if err != nil {
		t.Fatalf("queryTestablePermissions: %v", err)
	}

	if len(first.Permissions) != 10 || first.NextPageToken == "" || first.Permissions[0].CustomRolesSupportLevel != "SUPPORTED" {
		t.Fatalf("page 1 = %+v", first)
	}

	req.PageToken = first.NextPageToken

	second, err := svc.Permissions.QueryTestablePermissions(req).Do()
	if err != nil || second.Permissions[0].Name == first.Permissions[0].Name {
		t.Fatalf("page 2 = %+v, err %v", second, err)
	}

	_, err = svc.Permissions.QueryTestablePermissions(&iamv1.QueryTestablePermissionsRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
}

func TestCustomRoleRejectsUnknownPermission(t *testing.T) {
	svc := newSDKService(t)
	parent := "projects/" + testProject

	_, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "bad",
		Role:   &iamv1.Role{Title: "bad", IncludedPermissions: []string{"storage.buckets.get", "not.a.perm"}},
	}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	if err == nil || !strings.Contains(err.Error(), "not.a.perm") {
		t.Fatalf("error should name the permission: %v", err)
	}

	name := createMaskRole(t, svc, parent)

	_, err = svc.Projects.Roles.Patch(name, &iamv1.Role{IncludedPermissions: []string{"nope.nope.nope"}}).
		UpdateMask("includedPermissions").Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	// A real permission of a known service outside the catalog stays valid.
	if _, err = svc.Projects.Roles.Patch(name, &iamv1.Role{IncludedPermissions: []string{"spanner.databases.select"}}).
		UpdateMask("includedPermissions").Do(); err != nil {
		t.Fatalf("known-service permission rejected: %v", err)
	}
}

func TestRoleEtagChangesOnEveryUpdate(t *testing.T) {
	svc := newSDKService(t)
	name := createMaskRole(t, svc, "projects/"+testProject)

	before, err := svc.Projects.Roles.Get(name).Do()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	// An update that changes nothing still mints a new etag.
	after, err := svc.Projects.Roles.Patch(name, &iamv1.Role{Title: before.Title}).UpdateMask("title").Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if after.Etag == before.Etag {
		t.Fatalf("etag did not change on update: %s", after.Etag)
	}

	_, err = svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "x", Etag: before.Etag}).UpdateMask("title").Do()
	requireAPIError(t, err, http.StatusConflict, "ABORTED")

	if _, err = svc.Projects.Roles.Patch(name, &iamv1.Role{Title: "x", Etag: after.Etag}).UpdateMask("title").Do(); err != nil {
		t.Fatalf("patch with current etag: %v", err)
	}
}

func TestRoleListShowDeletedAndView(t *testing.T) {
	svc := newSDKService(t)
	parent := "projects/" + testProject
	name := createMaskRole(t, svc, parent)

	if _, err := svc.Projects.Roles.Delete(name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	live, err := svc.Projects.Roles.List(parent).Do()
	if err != nil || len(live.Roles) != 0 {
		t.Fatalf("live list = %+v, err %v", live, err)
	}

	all, err := svc.Projects.Roles.List(parent).ShowDeleted(true).View("FULL").Do()
	if err != nil {
		t.Fatalf("showDeleted: %v", err)
	}

	if len(all.Roles) != 1 || !all.Roles[0].Deleted || len(all.Roles[0].IncludedPermissions) != 2 {
		t.Fatalf("showDeleted list = %+v", all.Roles)
	}

	basic, err := svc.Projects.Roles.List(parent).ShowDeleted(true).Do()
	if err != nil || len(basic.Roles) != 1 || len(basic.Roles[0].IncludedPermissions) != 0 {
		t.Fatalf("BASIC view leaked permissions: %+v, err %v", basic, err)
	}
}

func TestOrganizationRoleParityWithProjectRoles(t *testing.T) {
	svc := newSDKService(t)
	parent := "organizations/o-1"

	if _, err := svc.Organizations.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "orgRole",
		Role:   &iamv1.Role{Title: "o", IncludedPermissions: []string{"not.a.perm"}},
	}).Do(); err == nil {
		t.Fatal("org role with an unknown permission was accepted")
	}

	if _, err := svc.Organizations.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "orgRole",
		Role:   &iamv1.Role{Title: "o", IncludedPermissions: []string{"storage.buckets.get"}},
	}).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := svc.Organizations.Roles.Delete(parent + "/roles/orgRole").Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	list, err := svc.Organizations.Roles.List(parent).ShowDeleted(true).Do()
	if err != nil || len(list.Roles) != 1 || !list.Roles[0].Deleted {
		t.Fatalf("org showDeleted = %+v, err %v", list, err)
	}
}
