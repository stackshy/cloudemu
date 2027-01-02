package gcproles

import (
	"slices"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	r, ok := Lookup("roles/viewer")
	if !ok || r.Title != "Viewer" || r.Stage != StageGA || len(r.Permissions) == 0 {
		t.Fatalf("viewer = %+v, ok %v", r, ok)
	}

	if _, ok := Lookup("roles/does.not.exist"); ok {
		t.Fatal("unknown role resolved")
	}

	if Held("roles/does.not.exist") != nil {
		t.Fatal("unknown role holds permissions")
	}
}

func TestRolesSortedAndPermissionsSorted(t *testing.T) {
	roles := Roles()
	if !slices.IsSortedFunc(roles, func(a, b Role) int { return compare(a.Name, b.Name) }) {
		t.Fatal("Roles() is not sorted")
	}

	for _, r := range roles {
		if !slices.IsSorted(r.Permissions) {
			t.Fatalf("%s permissions are not sorted", r.Name)
		}

		for _, p := range r.Permissions {
			if _, ok := permissions().byName[p]; !ok {
				t.Fatalf("%s carries unknown permission %q", r.Name, p)
			}
		}
	}

	perms := Permissions()
	if len(perms) < 100 || !slices.IsSortedFunc(perms, func(a, b Permission) int { return compare(a.Name, b.Name) }) {
		t.Fatalf("Permissions() = %d entries, sorted %v", len(perms), true)
	}
}

func TestOwnerIncludesViewer(t *testing.T) {
	owner, _ := Lookup("roles/owner")
	viewer, _ := Lookup("roles/viewer")

	for _, p := range viewer.Permissions {
		if !slices.Contains(owner.Permissions, p) {
			t.Fatalf("owner lacks viewer permission %s", p)
		}
	}
}

func TestValid(t *testing.T) {
	cases := map[string]bool{
		"storage.buckets.get":                    true,
		"spanner.databases.select":               true,
		"not.a.perm":                             false,
		"storage.buckets":                        false,
		"storage":                                false,
		"":                                       false,
		"Storage.buckets.get":                    false,
		"storage.objects.geet":                   false,
		"iam.denypolicies.create":                false,
		"iam.denypolicies.get":                   true,
		"cloudoptimization.operations.get":       true,
		"iam.googleapis.com/denypolicies.get":    true,
		"iam.googleapis.com/denypolicies.create": false,
		"agentregistry.aiApplications.createPolicyBinding": true, // TESTING
		"storage.buckets.get ":                             false,
	}

	for p, want := range cases {
		if got := Valid(p); got != want {
			t.Errorf("Valid(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestHasResource(t *testing.T) {
	for resource, want := range map[string]bool{
		"storage.objects": true, "iam.serviceAccountKeys": true, "storage.objects.get": false, "storage": false, "": false,
	} {
		if got := HasResource(resource); got != want {
			t.Errorf("HasResource(%q) = %v, want %v", resource, got, want)
		}
	}
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}

	return 0
}

// TestValidAcceptsRealPermissionsAcrossServices: real custom-role permissions
// from services the role catalog doesn't cover are still accepted.
func TestValidAcceptsRealPermissionsAcrossServices(t *testing.T) {
	for _, p := range []string{
		"certificatemanager.certs.get", "vpcaccess.connectors.get", "cloudscheduler.jobs.create",
		"datafusion.instances.get", "healthcare.datasets.get", "notebooks.instances.get",
		"cloudasset.assets.searchAllResources", "networkmanagement.connectivitytests.get",
		"securitycenter.findings.list", "privateca.certificates.create", "firebaserules.rulesets.get",
		"dlp.inspectTemplates.get", "servicenetworking.services.addSubnetwork", "speech.recognizers.list",
		"cloudtranslate.glossaries.get", "file.instances.get", "osconfig.patchJobs.exec",
	} {
		if !Valid(p) {
			t.Errorf("Valid(%q) = false, want true", p)
		}
	}
}

func TestValidScope(t *testing.T) {
	for scope, want := range map[string]bool{
		"https://www.googleapis.com/auth/cloud-platform":                true,
		"https://www.googleapis.com/auth/devstorage.full_control":       true,
		"https://www.googleapis.com/auth/sqlservice.login":              true,
		"https://www.googleapis.com/auth/firebase.database":             true,
		"https://www.googleapis.com/auth/firebase.remoteconfig":         true,
		"https://www.googleapis.com/auth/chat.spaces.pins":              true,
		"https://www.googleapis.com/auth/chat.spaces.pins.readonly":     true,
		"https://www.googleapis.com/auth/gmail.drafts":                  true,
		"https://www.googleapis.com/auth/chrome.management.browsers":    true,
		"https://www.googleapis.com/auth/earthengine":                   true,
		"https://www.googleapis.com/auth/earthengine.readonly":          true,
		"https://www.googleapis.com/auth/generative-language.retriever": true,
		"https://www.googleapis.com/auth/prediction":                    true,
		"https://www.googleapis.com/auth/admanager.readonly":            true,
		"https://www.googleapis.com/auth/alloydb.login":                 true,
		"https://www.googleapis.com/auth/bigquery.readonly":             true,
		"https://www.googleapis.com/auth/chronicle":                     true,
		"https://www.googleapis.com/auth/photoslibrary.readonly":        true,
		"https://www.googleapis.com/auth/script.external_request":       true,
		"https://mail.google.com/":                                      true,
		"openid":                                                        true,
		"":                                                              false,
		"cloud-platform":                                                false,
		"https://www.googleapis.com/auth/":                              false,
		"https://www.googleapis.com/auth/not-a-real-scope":              false,
		"https://www.googleapis.com/auth/somescope":                     false,
		"http://www.googleapis.com/auth/cloud-platform":                 false,
		"https://www.googleapis.com/auth/cloud-platform,openid":         false,
		"https://www.googleapis.com/auth/CLOUD-PLATFORM":                false,
	} {
		if got := ValidScope(scope); got != want {
			t.Errorf("ValidScope(%q) = %v, want %v", scope, got, want)
		}
	}
}

// TestDataIsWellFormed: every line of the embedded files has all its columns,
// known enum values and no duplicate role or permission.
func TestDataIsWellFormed(t *testing.T) {
	seen := map[string]bool{}

	for _, rec := range records(permissionData, permissionFields) {
		if len(rec) != permissionFields {
			t.Fatalf("permissions.txt: bad line %q", rec)
		}

		if !slices.Contains([]string{"SUPPORTED", "TESTING", supportNone}, rec[1]) {
			t.Fatalf("permissions.txt: %s has support level %q", rec[0], rec[1])
		}

		for _, verb := range strings.Fields(rec[3]) {
			if name := rec[0] + "." + verb; seen[name] {
				t.Fatalf("permissions.txt lists %s twice", name)
			} else {
				seen[name] = true
			}
		}
	}

	for _, rec := range records(roleData, roleFields) {
		if len(rec) != roleFields || !strings.HasPrefix(rec[0], Prefix) || rec[2] == "" {
			t.Fatalf("roles.txt: bad line %q", rec)
		}

		if seen[rec[0]] {
			t.Fatalf("roles.txt lists %s twice", rec[0])
		}

		seen[rec[0]] = true

		if rec[1] != StageGA && rec[1] != StageBeta {
			t.Fatalf("roles.txt: %s has stage %q", rec[0], rec[1])
		}
	}

	for _, r := range basicRoles() {
		if len(Held(r.Name)) == 0 {
			t.Fatalf("basic role %s has no permissions", r.Name)
		}
	}
}
