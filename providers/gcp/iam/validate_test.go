package iam

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// requireInvalid fails unless err is InvalidArgument with exactly message want.
func requireInvalid(t *testing.T, err error, want string) {
	t.Helper()

	if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != want {
		t.Errorf("error = %v, want InvalidArgument %q", err, want)
	}
}

func TestCheckParent(t *testing.T) {
	m, _ := newLifecycleMock()

	for _, parent := range []string{
		"projects/demo", "projects/my-project-1", "projects/123456", "projects/" + strings.Repeat("a", maxProjectIDLen),
		"projects/example.com:my-project", "organizations/123456",
	} {
		if err := m.CheckParent(parent); err != nil {
			t.Errorf("CheckParent(%q) = %v, want nil", parent, err)
		}
	}

	for _, project := range []string{
		"", "-", "Demo", "1demo", "demo-", "demo_1", strings.Repeat("a", maxProjectIDLen+1),
		"example.com:", "example.com:123", "organizations:123",
	} {
		requireInvalid(t, m.CheckParent("projects/"+project), "Invalid project ID '"+project+"' in parent 'projects/"+project+
			"': it must be at most 30 lowercase letters, digits and hyphens, start with a letter and not end with a hyphen.")
	}

	for _, org := range []string{"", "acme", "12a"} {
		requireInvalid(t, m.CheckParent("organizations/"+org),
			"Invalid organization ID '"+org+"' in parent 'organizations/"+org+"': it must be numeric.")
	}
}

func TestCheckRolePermissions(t *testing.T) {
	const (
		project   = "projects/demo"
		org       = "organizations/123"
		read      = "storage.objects.get"
		orgGet    = "resourcemanager.organizations.get"
		folderGet = "resourcemanager.folders.get"
	)

	m, _ := newLifecycleMock()

	for parent, perms := range map[string][]string{
		project: {read, "resourcemanager.projects.get"},
		org:     {read, orgGet, folderGet},
	} {
		if err := m.CheckRolePermissions(parent, perms); err != nil {
			t.Errorf("CheckRolePermissions(%q, %v) = %v, want nil", parent, perms, err)
		}
	}

	if err := m.CheckRolePermissions(project, nil); err != nil {
		t.Errorf("no permissions: %v, want nil", err)
	}

	for _, tc := range []struct{ parent, perm, want string }{
		{project, orgGet, "Permission " + orgGet + " is not valid."},
		{project, folderGet, "Permission " + folderGet + " is not valid."},
		{project, "storage.objects.nope", "Permission storage.objects.nope is not valid."},
		{org, "storage.objects.nope", "Permission storage.objects.nope is not valid."},
		{org, "", `Permission "" is not valid.`},
	} {
		requireInvalid(t, m.CheckRolePermissions(tc.parent, []string{read, tc.perm}), tc.want)
	}
}

func TestCheckTestedPermissions(t *testing.T) {
	m, _ := newLifecycleMock()

	for _, perms := range [][]string{nil, {"iam.serviceAccounts.get", "storage.objects.get"}} {
		if err := m.CheckTestedPermissions(perms); err != nil {
			t.Errorf("CheckTestedPermissions(%v) = %v, want nil", perms, err)
		}
	}

	for _, p := range []string{"*", "storage.*", "storage.*.get"} {
		requireInvalid(t, m.CheckTestedPermissions([]string{"iam.serviceAccounts.get", p}),
			"Permission "+p+" is not valid: permissions with wildcards are not allowed.")
	}
}
