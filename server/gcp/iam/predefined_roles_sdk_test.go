package iam_test

import (
	"context"
	"fmt"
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

	seen := map[string][]string{}

	err = svc.Roles.List().PageSize(7).View("FULL").Pages(context.Background(), func(p *iamv1.ListRolesResponse) error {
		for _, r := range p.Roles {
			if _, dup := seen[r.Name]; dup {
				t.Errorf("duplicate FULL role %s", r.Name)
			}

			seen[r.Name] = r.IncludedPermissions
		}

		return nil
	})
	if err != nil {
		t.Fatalf("pages: %v", err)
	}

	for _, want := range []string{"roles/owner", "roles/editor", "roles/viewer", "roles/iam.serviceAccountUser"} {
		perms, ok := seen[want]
		if !ok || len(perms) == 0 {
			t.Errorf("catalog is missing or has empty permissions for %s (present=%v, len=%d)", want, ok, len(perms))
		}
	}
}

func TestQueryGrantableRolesIncludesCustomRoles(t *testing.T) {
	svc := newSDKService(t)
	createMaskRole(t, svc, "projects/"+testProject)

	names := map[string]bool{}
	pageToken := ""

	for {
		res, err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{
			FullResourceName: "//cloudresourcemanager.googleapis.com/projects/" + testProject,
			PageSize:         2000,
			PageToken:        pageToken,
		}).Do()
		if err != nil {
			t.Fatalf("queryGrantableRoles: %v", err)
		}

		for _, r := range res.Roles {
			names[r.Name] = true
		}

		if res.NextPageToken == "" {
			break
		}

		pageToken = res.NextPageToken
	}

	if !names["roles/viewer"] || !names["projects/"+testProject+"/roles/maskRole"] {
		t.Fatalf("grantable roles missing viewer or maskRole (total %d)", len(names))
	}

	pageToken = ""

	for {
		other, err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{
			FullResourceName: "//cloudresourcemanager.googleapis.com/projects/someone-else",
			PageSize:         2000,
			PageToken:        pageToken,
		}).Do()
		if err != nil {
			t.Fatalf("queryGrantableRoles other: %v", err)
		}

		for _, r := range other.Roles {
			if strings.HasPrefix(r.Name, "projects/") {
				t.Fatalf("custom role of another project leaked: %s", r.Name)
			}
		}

		if other.NextPageToken == "" {
			break
		}

		pageToken = other.NextPageToken
	}

	_, err := svc.Roles.QueryGrantableRoles(&iamv1.QueryGrantableRolesRequest{}).Do()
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

// TestCustomRoleValidatesExactPermissions pins GCP-055: a custom role accepts
// exactly the permissions Google lists as SUPPORTED or TESTING.
func TestCustomRoleValidatesExactPermissions(t *testing.T) {
	svc := newSDKService(t)
	org, project := "organizations/845301245771", "projects/"+testProject

	create := func(parent, id, perm string) error {
		req := &iamv1.CreateRoleRequest{
			RoleId: id,
			Role:   &iamv1.Role{Title: "Archive viewer", IncludedPermissions: []string{perm}, Stage: "GA"},
		}

		if parent == org {
			_, err := svc.Organizations.Roles.Create(parent, req).Do()
			return err
		}

		_, err := svc.Projects.Roles.Create(parent, req).Do()

		return err
	}

	for i, perm := range []string{
		"cloudoptimization.operations.get",
		"iam.googleapis.com/denypolicies.get",
		"iam.denypolicies.get",
		"agentregistry.aiApplications.createPolicyBinding", // TESTING
	} {
		for _, parent := range []string{org, project} {
			if err := create(parent, fmt.Sprintf("good_%d", i), perm); err != nil {
				t.Errorf("%s in %s: %v", perm, parent, err)
			}
		}
	}

	for _, perm := range []string{"iam.denypolicies.create", "iam.googleapis.com/denypolicies.create", "storage.objects.geet"} {
		for _, parent := range []string{org, project} {
			err := create(parent, "bad_role", perm)
			if err == nil {
				t.Fatalf("%s in %s was accepted", perm, parent)
			}

			requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

			if !strings.Contains(err.Error(), perm) {
				t.Errorf("error does not name %s: %v", perm, err)
			}
		}
	}
}

// TestQueryTestablePermissionsSupportLevels pins GCP-055: the support level of
// a permission matches what custom role creation accepts.
func TestQueryTestablePermissionsSupportLevels(t *testing.T) {
	svc := newSDKService(t)
	levels := map[string]string{}

	err := svc.Permissions.QueryTestablePermissions(&iamv1.QueryTestablePermissionsRequest{
		FullResourceName: "//cloudresourcemanager.googleapis.com/projects/" + testProject,
		PageSize:         1000,
	}).Pages(context.Background(), func(p *iamv1.QueryTestablePermissionsResponse) error {
		for _, perm := range p.Permissions {
			levels[perm.Name] = perm.CustomRolesSupportLevel
		}

		return nil
	})
	if err != nil {
		t.Fatalf("queryTestablePermissions: %v", err)
	}

	for perm, want := range map[string]string{
		"storage.objects.get":                              "SUPPORTED",
		"iam.denypolicies.create":                          "NOT_SUPPORTED",
		"agentregistry.aiApplications.createPolicyBinding": "TESTING",
	} {
		if levels[perm] != want {
			t.Errorf("%s support level = %q, want %q", perm, levels[perm], want)
		}
	}
}

// TestPredefinedRolesMatchGoogle pins GCP-075 and GCP-076: the documented
// predefined roles exist, in get and list, with their full permissions.
func TestPredefinedRolesMatchGoogle(t *testing.T) {
	svc := newSDKService(t)

	listed := map[string]bool{}

	err := svc.Roles.List().PageSize(1000).Pages(context.Background(), func(p *iamv1.ListRolesResponse) error {
		for _, r := range p.Roles {
			listed[r.Name] = true
		}

		return nil
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	for name, title := range map[string]string{
		"roles/iam.securityReviewer":     "Security Reviewer",
		"roles/iam.securityAdmin":        "Security Admin",
		"roles/iam.serviceAccountViewer": "View Service Accounts",
		"roles/admin":                    "Admin",
		"roles/writer":                   "Writer",
		"roles/reader":                   "Reader",
	} {
		got, gerr := svc.Roles.Get(name).Do()
		if gerr != nil {
			t.Errorf("get %s: %v", name, gerr)
			continue
		}

		if got.Title != title || len(got.IncludedPermissions) == 0 || !listed[name] {
			t.Errorf("%s: title %q, %d permissions, listed %v", name, got.Title, len(got.IncludedPermissions), listed[name])
		}
	}

	viewer, err := svc.Roles.Get("roles/storage.objectViewer").Do()
	if err != nil {
		t.Fatalf("get objectViewer: %v", err)
	}

	want := []string{
		"resourcemanager.projects.get", "resourcemanager.projects.list", "storage.folders.get", "storage.folders.list",
		"storage.managedFolders.get", "storage.managedFolders.list", "storage.objects.get", "storage.objects.list",
	}
	if !slices.Equal(viewer.IncludedPermissions, want) {
		t.Errorf("objectViewer permissions = %v, want %v", viewer.IncludedPermissions, want)
	}
}
