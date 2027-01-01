package iam

import (
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestChildTypesAreInTheCatalog finds a misspelled type, which no permission
// would ever match.
func TestChildTypesAreInTheCatalog(t *testing.T) {
	for parent, children := range childTypes() {
		service, _, _ := strings.Cut(parent, ".")
		names := []string{parent}

		if children != allChildTypes {
			for _, child := range strings.Fields(children) {
				names = append(names, service+"."+child)
			}
		}

		for _, name := range names {
			if !gcproles.HasResource(name) {
				t.Errorf("%s: the catalog has no permissions for %s", parent, name)
			}
		}
	}
}

// A Go program gets the roles and permissions of a resource without the server.
func TestRoleQueriesOfAResource(t *testing.T) {
	const (
		project = "//cloudresourcemanager.googleapis.com/projects/demo"
		org     = "//cloudresourcemanager.googleapis.com/organizations/123"
		bucket  = "//storage.googleapis.com/projects/_/buckets/b"
	)

	m := newTestMock()
	ctx := scope.WithProject(t.Context(), "demo")

	for id, perm := range map[string]string{"reader": "storage.objects.get", "publisher": "pubsub.topics.publish"} {
		_, err := m.CreateRole(ctx, driver.RoleConfig{
			Name: id, Path: "demo", AssumeRolePolicyDoc: `{"includedPermissions":["` + perm + `"]}`,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := m.QueryGrantableRoles(ctx, bucket)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(got.Predefined, "roles/storage.objectViewer") || slices.Contains(got.Predefined, "roles/pubsub.publisher") {
		t.Errorf("predefined roles of a bucket: %d, want the storage ones only", len(got.Predefined))
	}

	if got.Scope != "" || len(got.Custom) != 0 {
		t.Errorf("custom roles of a bucket in no project = %q %v, want none", got.Scope, got.Custom)
	}

	got, err = m.QueryGrantableRoles(ctx, project)
	if err != nil || got.Scope != "demo" || len(got.Custom) != 2 {
		t.Errorf("project = %+v, %v, want the two custom roles of demo", got, err)
	}

	testable := func(resource string) []string {
		perms, perr := m.QueryTestablePermissions(ctx, resource)
		if perr != nil {
			t.Fatal(perr)
		}

		names := make([]string, len(perms))
		for i := range perms {
			names[i] = perms[i].Name
		}

		return names
	}

	above := []string{
		"resourcemanager.organizations.get", "resourcemanager.folders.get",
		"billing.accounts.create", "accesscontextmanager.policies.create",
	}
	onProject, onOrg := testable(project), testable(org)

	for _, p := range above {
		if slices.Contains(onProject, p) || !slices.Contains(onOrg, p) {
			t.Errorf("%s: want it on an organization and not on a project", p)
		}
	}

	onBucket := testable(bucket)
	if !slices.Contains(onBucket, "storage.objects.get") || slices.Contains(onBucket, "pubsub.topics.publish") {
		t.Errorf("permissions of a bucket: %d, want the storage ones only", len(onBucket))
	}

	for _, bad := range []string{"", "projects/demo"} {
		if _, err := m.QueryGrantableRoles(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("grantable %q: %v, want InvalidArgument", bad, err)
		}

		if _, err := m.QueryTestablePermissions(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("testable %q: %v, want InvalidArgument", bad, err)
		}
	}
}

// Entity types and features live below a featurestore.
func TestFeaturestoreScopeIncludesWhatIsBelowIt(t *testing.T) {
	const store = "//aiplatform.googleapis.com/projects/demo/locations/us-central1/featurestores/fs"

	m := newTestMock()

	for resource, perms := range map[string][]string{
		store:                        {"aiplatform.entityTypes.create", "aiplatform.features.create"},
		store + "/entityTypes/etype": {"aiplatform.features.create"},
	} {
		got, err := m.QueryTestablePermissions(t.Context(), resource)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range perms {
			if !slices.ContainsFunc(got, func(p gcproles.Permission) bool { return p.Name == want }) {
				t.Errorf("%s: %s is not testable", resource, want)
			}
		}
	}
}

// The roles reference lists no permission for the Database Role User role, but
// it is grantable on a Spanner instance or database.
func TestSpannerDatabaseRoleUserIsGrantable(t *testing.T) {
	const (
		role     = "roles/spanner.databaseRoleUser"
		instance = "//spanner.googleapis.com/projects/demo/instances/i"
	)

	m := newTestMock()

	for resource, want := range map[string]bool{
		"//cloudresourcemanager.googleapis.com/projects/demo": true,
		instance:                   true,
		instance + "/databases/db": true,
		"//storage.googleapis.com/projects/_/buckets/b": false,
	} {
		got, err := m.QueryGrantableRoles(t.Context(), resource)
		if err != nil {
			t.Fatal(err)
		}

		if slices.Contains(got.Predefined, role) != want {
			t.Errorf("%s: %s grantable = %t, want %t", resource, role, !want, want)
		}
	}
}

// Dataset versions and data items live below a dataset.
func TestDatasetScopeIncludesWhatIsBelowIt(t *testing.T) {
	const (
		dataset = "//aiplatform.googleapis.com/projects/demo/locations/us-central1/datasets/d"
		perm    = "aiplatform.datasetVersions.create"
	)

	m := newTestMock()
	ctx := scope.WithProject(t.Context(), "demo")

	_, err := m.CreateRole(ctx, driver.RoleConfig{
		Name: "versioner", Path: "demo", AssumeRolePolicyDoc: `{"includedPermissions":["` + perm + `"]}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	testable, err := m.QueryTestablePermissions(ctx, dataset)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(testable, func(p gcproles.Permission) bool { return p.Name == perm }) {
		t.Errorf("%s is not testable on a dataset", perm)
	}

	grantable, err := m.QueryGrantableRoles(ctx, dataset)
	if err != nil || len(grantable.Custom) != 1 {
		t.Errorf("custom roles of a dataset = %+v, %v, want the one with %s", grantable, err, perm)
	}
}

// A caller that lists every project still gets the custom roles of the
// resource's project only.
func TestGrantableCustomRolesStayInTheResourceProject(t *testing.T) {
	m := newTestMock()

	for _, project := range []string{"demo", "other"} {
		_, err := m.CreateRole(scope.WithProject(t.Context(), project), driver.RoleConfig{
			Name: "reader", Path: project, AssumeRolePolicyDoc: `{"includedPermissions":["storage.objects.get"]}`,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := m.QueryGrantableRoles(scope.AllProjects(t.Context()),
		"//cloudresourcemanager.googleapis.com/projects/demo")
	if err != nil || len(got.Custom) != 1 {
		t.Fatalf("custom roles = %+v, %v, want the one of demo", got, err)
	}
}
