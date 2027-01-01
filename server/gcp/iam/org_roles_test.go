package iam_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	iamv1 "google.golang.org/api/iam/v1"
)

// TestOrgCustomRoleLifecycle pins GIAM-N2: organization custom roles are
// served (CRUD and undelete), live apart from a same-id project role, and a
// binding on organizations/{o}/roles/{id} grants that role's permissions.
func TestOrgCustomRoleLifecycle(t *testing.T) {
	svc := newSDKService(t)
	org := "organizations/1234"
	name := org + "/roles/orgRole"

	created, err := svc.Organizations.Roles.Create(org, &iamv1.CreateRoleRequest{
		RoleId: "orgRole",
		Role:   &iamv1.Role{Title: "org", IncludedPermissions: []string{"storage.objects.get"}, Stage: "GA"},
	}).Do()
	if err != nil {
		t.Fatalf("create org role: %v", err)
	}

	if created.Name != name {
		t.Fatalf("created name = %q, want %q", created.Name, name)
	}

	createProjectRole(t, svc, "p-a", "orgRole", "storage.objects.list")

	got, err := svc.Organizations.Roles.Get(name).Do()
	if err != nil || got.IncludedPermissions[0] != "storage.objects.get" {
		t.Fatalf("get org role = %+v, %v", got, err)
	}

	if _, err := svc.Organizations.Roles.Patch(name, &iamv1.Role{Title: "renamed", IncludedPermissions: []string{"storage.objects.get"}, Stage: "GA"}).Do(); err != nil {
		t.Fatalf("patch org role: %v", err)
	}

	list, err := svc.Organizations.Roles.List(org).Do()
	if err != nil || len(list.Roles) != 1 || list.Roles[0].Name != name || list.Roles[0].Title != "renamed" {
		t.Fatalf("list org roles = %+v, %v", list, err)
	}

	sa, err := svc.Projects.ServiceAccounts.Create("projects/p-a", &iamv1.CreateServiceAccountRequest{AccountId: "orgbinder"}).Do()
	if err != nil {
		t.Fatalf("create SA: %v", err)
	}

	resource := "projects/p-a/serviceAccounts/" + sa.Email
	if _, err := svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{Bindings: []*iamv1.Binding{{Role: name, Members: []string{"user:x@example.com"}}}},
	}).Do(); err != nil {
		t.Fatalf("setIamPolicy: %v", err)
	}

	held, err := svc.Projects.ServiceAccounts.TestIamPermissions(resource, &iamv1.TestIamPermissionsRequest{
		Permissions: []string{"storage.objects.get", "storage.objects.list"},
	}).Do()
	if err != nil || len(held.Permissions) != 1 || held.Permissions[0] != "storage.objects.get" {
		t.Fatalf("held = %+v, %v; want [org.perm]", held, err)
	}

	if _, err := svc.Organizations.Roles.Delete(name).Do(); err != nil {
		t.Fatalf("delete org role: %v", err)
	}

	if gone, err := svc.Organizations.Roles.Get(name).Do(); err != nil || !gone.Deleted {
		t.Fatalf("get after delete: %+v, %v; want deleted=true", gone, err)
	}

	if _, err := svc.Projects.Roles.Get("projects/p-a/roles/orgRole").Do(); err != nil {
		t.Fatalf("project role after org delete: %v", err)
	}

	if _, err := svc.Organizations.Roles.Undelete(name, &iamv1.UndeleteRoleRequest{}).Do(); err != nil {
		t.Fatalf("undelete org role: %v", err)
	}
}

// TestCustomRoleQuotaError pins GCP-058: role 301 of a project or organization
// fails with 429 RESOURCE_EXHAUSTED.
func TestCustomRoleQuotaError(t *testing.T) {
	svc := newSDKService(t)

	create := map[string]func(id string) error{
		"project": func(id string) error {
			_, err := svc.Projects.Roles.Create("projects/"+testProject, &iamv1.CreateRoleRequest{RoleId: id}).Do()
			return err
		},
		"organization": func(id string) error {
			_, err := svc.Organizations.Roles.Create("organizations/1234", &iamv1.CreateRoleRequest{RoleId: id}).Do()
			return err
		},
	}

	for scope, do := range create {
		for i := range 300 {
			if err := do(fmt.Sprintf("Reader_%d", i)); err != nil {
				t.Fatalf("%s role %d: %v", scope, i, err)
			}
		}

		err := do("Reader_300")
		requireAPIError(t, err, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED")

		if err == nil || !strings.Contains(err.Error(), "Maximum is: 300") {
			t.Errorf("%s: error does not name the limit: %v", scope, err)
		}
	}
}

// TestCreateRejectsInvalidParent pins GCP-057: roles and service accounts are
// only created under a complete project or organization ID.
func TestCreateRejectsInvalidParent(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)
	role := `{"roleId":"Reader","role":{"title":"r","includedPermissions":["storage.objects.get"]}}`
	account := `{"accountId":"worker-1"}`

	for _, tc := range []struct {
		parent string
		ok     bool
	}{
		{"projects/*", false},
		{"projects/-", false},
		{"projects/UPPER_bad", false},
		{"projects/9lives", false},
		{"projects/ends-", false},
		{"projects/" + strings.Repeat("a", 31), false},
		{"projects/nodomain:my-project", false},
		{"projects/example.com:Bad", false},
		{"projects/organizations:778", false},
		{"projects/organizations:bad", false},
		{"organizations/*", false},
		{"organizations/-", false},
		{"organizations/company-name", false},
		{"projects/demo", true},
		{"projects/" + strings.Repeat("a", 30), true},
		{"projects/415104041262", true},
		{"projects/example.com:my-project", true},
		{"organizations/845301245771", true},
	} {
		bodies := map[string]string{"/roles": role}
		if strings.HasPrefix(tc.parent, "projects/") {
			bodies["/serviceAccounts"] = account
		}

		for collection, body := range bodies {
			code, out := call(h, http.MethodPost, "/v1/"+tc.parent+collection, body)

			switch {
			case tc.ok && code != http.StatusOK:
				t.Errorf("POST %s%s = %d %s, want 200", tc.parent, collection, code, out)
			case !tc.ok && (code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") || !strings.Contains(out, tc.parent)):
				t.Errorf("POST %s%s = %d %s, want 400 naming the parent", tc.parent, collection, code, out)
			}
		}
	}

	// A domain-scoped project gives its accounts a reversed domain.
	email := "worker-1@my-project.example.com.iam.gserviceaccount.com"
	if code, out := call(h, http.MethodGet, "/v1/projects/example.com:my-project/serviceAccounts/"+email, ""); code != http.StatusOK {
		t.Errorf("get account of a domain-scoped project = %d %s", code, out)
	}

	// A /v1/projects/ path whose project starts with orgScopePrefix must be
	// refused for every method and never reach the organization's role.
	const orgRole = "/v1/organizations/845301245771/roles/Reader"
	const forgedParent = "projects/organizations:845301245771"
	const forgedRole = "/v1/" + forgedParent + "/roles/Reader"

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/" + forgedParent + "/roles", ""},
		{http.MethodGet, forgedRole, ""},
		{http.MethodDelete, forgedRole, ""},
		{http.MethodPatch, forgedRole, `{"title":"hijacked"}`},
		{http.MethodPost, forgedRole + ":undelete", "{}"},
	} {
		code, out := call(h, tc.method, tc.path, tc.body)
		if code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") || !strings.Contains(out, forgedParent) {
			t.Errorf("%s %s = %d %s, want 400 INVALID_ARGUMENT naming %s", tc.method, tc.path, code, out, forgedParent)
		}
	}

	if code, out := call(h, http.MethodGet, orgRole, ""); code != http.StatusOK || strings.Contains(out, `"deleted":true`) {
		t.Errorf("organization role after forged calls = %d %s, want live 200", code, out)
	}
}

// TestUnknownChildPathLeavesParentAlone pins GCP-059: a request on a path below
// a role, account or key is a 404 and does not act on that resource.
func TestUnknownChildPathLeavesParentAlone(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)

	must := func(method, path, body string) string {
		t.Helper()

		code, out := call(h, method, path, body)
		if code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, path, code, out)
		}

		return out
	}

	role := `{"roleId":"Reader","role":{"title":"r","includedPermissions":["storage.objects.get"]}}`
	accounts := "/v1/projects/demo/serviceAccounts"
	account := accounts + "/worker-1@demo.iam.gserviceaccount.com"

	must(http.MethodPost, "/v1/projects/demo/roles", role)
	must(http.MethodPost, "/v1/organizations/123/roles", role)
	must(http.MethodPost, accounts, `{"accountId":"worker-1"}`)

	var key struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(must(http.MethodPost, account+"/keys", "{}")), &key); err != nil {
		t.Fatal(err)
	}

	for parent, children := range map[string][]string{
		"/v1/projects/demo/roles/Reader":     {"/bindings", "//bindings", "/a/b/c", "/bindings:undelete"},
		"/v1/organizations/123/roles/Reader": {"/bindings"},
		"/v1/" + key.Name:                    {"/versions", "/versions/1", "/versions/1:disable"},
		account:                              {"/bogus", "//keys", "/keys//x"},
	} {
		before := must(http.MethodGet, parent, "")

		for _, child := range children {
			for _, method := range []string{http.MethodDelete, http.MethodGet, http.MethodPatch, http.MethodPost} {
				if code, out := call(h, method, parent+child, "{}"); code != http.StatusNotFound {
					t.Errorf("%s %s%s = %d %s, want 404", method, parent, child, code, out)
				}
			}
		}

		if after := must(http.MethodGet, parent, ""); after != before {
			t.Errorf("%s changed: %s, was %s", parent, after, before)
		}
	}
}

// TestCustomRoleAlphaOmitsStage pins GCP-053: Google omits the stage field from
// returned custom role definitions when the role's launch stage is ALPHA.
func TestCustomRoleAlphaOmitsStage(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)
	rolePath := "/v1/projects/demo/roles/AlphaRole"

	assertNoStage := func(label, body string) string {
		t.Helper()

		var obj map[string]any
		if err := json.Unmarshal([]byte(body), &obj); err != nil {
			t.Fatalf("%s: unmarshal %q: %v", label, body, err)
		}

		if _, has := obj["stage"]; has {
			t.Errorf("%s: ALPHA role response must omit stage, got: %s", label, body)
		}

		etag, _ := obj["etag"].(string)

		return etag
	}

	code, created := call(h, http.MethodPost, "/v1/projects/demo/roles",
		`{"roleId":"AlphaRole","role":{"title":"Archive viewer","includedPermissions":["storage.objects.get"],"stage":"ALPHA"}}`)
	if code != http.StatusOK {
		t.Fatalf("create ALPHA = %d %s", code, created)
	}

	alphaEtag := assertNoStage("create", created)

	code, got := call(h, http.MethodGet, rolePath, "")
	if code != http.StatusOK {
		t.Fatalf("get ALPHA = %d %s", code, got)
	}

	assertNoStage("get", got)

	code, listBody := call(h, http.MethodGet, "/v1/projects/demo/roles", "")
	if code != http.StatusOK || strings.Contains(listBody, `"stage"`) {
		t.Fatalf("list ALPHA = %d %s, want stage omitted", code, listBody)
	}

	code, patched := call(h, http.MethodPatch, rolePath+"?updateMask=title", `{"title":"Renamed"}`)
	if code != http.StatusOK {
		t.Fatalf("patch ALPHA = %d %s", code, patched)
	}

	assertNoStage("patch", patched)

	code, deleted := call(h, http.MethodDelete, rolePath, "")
	if code != http.StatusOK {
		t.Fatalf("delete ALPHA = %d %s", code, deleted)
	}

	assertNoStage("delete", deleted)

	code, restored := call(h, http.MethodPost, rolePath+":undelete", "{}")
	if code != http.StatusOK {
		t.Fatalf("undelete ALPHA = %d %s", code, restored)
	}

	assertNoStage("undelete", restored)

	// GA is still returned and changing stage to GA changes the etag.
	code, gaBody := call(h, http.MethodPatch, rolePath+"?updateMask=stage", `{"stage":"GA"}`)
	if code != http.StatusOK || !strings.Contains(gaBody, `"stage":"GA"`) {
		t.Fatalf("patch to GA = %d %s, want stage GA", code, gaBody)
	}

	var ga map[string]any
	if err := json.Unmarshal([]byte(gaBody), &ga); err != nil {
		t.Fatal(err)
	}

	if ga["etag"] == alphaEtag {
		t.Errorf("changing stage from ALPHA to GA kept etag %q", alphaEtag)
	}
}

// TestProjectRoleRejectsOrgOnlyPermissions pins GCP-054: project-level custom
// roles reject organization- and folder-level Resource Manager permissions on
// create and patch, while organization-level roles and project permissions
// stay accepted.
func TestProjectRoleRejectsOrgOnlyPermissions(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)

	for _, perm := range []string{
		"resourcemanager.organizations.get",
		"resourcemanager.organizations.setIamPolicy",
		"resourcemanager.folders.get",
	} {
		code, out := call(h, http.MethodPost, "/v1/projects/demo/roles",
			`{"roleId":"BadProjRole","role":{"title":"r","includedPermissions":["`+perm+`"],"stage":"GA"}}`)
		if code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") ||
			!strings.Contains(out, "Permission "+perm+" is not valid.") {
			t.Errorf("create project role with %s = %d %s, want 400 INVALID_ARGUMENT", perm, code, out)
		}

		if code, out := call(h, http.MethodPost, "/v1/organizations/1234/roles",
			`{"roleId":"OrgOk_`+strings.ReplaceAll(perm, ".", "_")+`","role":{"title":"r","includedPermissions":["`+perm+`"],"stage":"GA"}}`); code != http.StatusOK {
			t.Errorf("create org role with %s = %d %s, want 200", perm, code, out)
		}
	}

	if code, out := call(h, http.MethodPost, "/v1/projects/demo/roles",
		`{"roleId":"ValidProjRole","role":{"title":"r","includedPermissions":["resourcemanager.projects.get"],"stage":"GA"}}`); code != http.StatusOK {
		t.Fatalf("create project role with resourcemanager.projects.get = %d %s, want 200", code, out)
	}

	code, out := call(h, http.MethodPatch, "/v1/projects/demo/roles/ValidProjRole?updateMask=includedPermissions",
		`{"includedPermissions":["resourcemanager.organizations.get"]}`)
	if code != http.StatusBadRequest || !strings.Contains(out, "Permission resourcemanager.organizations.get is not valid.") {
		t.Fatalf("patch project role with org perm = %d %s, want 400 INVALID_ARGUMENT", code, out)
	}

	code, got := call(h, http.MethodGet, "/v1/projects/demo/roles/ValidProjRole", "")
	if code != http.StatusOK || !strings.Contains(got, "resourcemanager.projects.get") {
		t.Fatalf("rejected patch changed role: %d %s", code, got)
	}
}

// TestDeleteRejectsNonEmptyBody pins GCP-060: IAM DELETE methods forbid a
// request body and must reject one without removing the resource.
func TestDeleteRejectsNonEmptyBody(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)
	roleBody := `{"roleId":"KeepRole","role":{"title":"r","includedPermissions":["storage.objects.get"],"stage":"GA"}}`

	if code, out := call(h, http.MethodPost, "/v1/projects/demo/roles", roleBody); code != http.StatusOK {
		t.Fatalf("create project role = %d %s", code, out)
	}

	if code, out := call(h, http.MethodPost, "/v1/organizations/1234/roles", roleBody); code != http.StatusOK {
		t.Fatalf("create org role = %d %s", code, out)
	}

	accounts := "/v1/projects/demo/serviceAccounts"
	saPath := accounts + "/keep-sa@demo.iam.gserviceaccount.com"

	if code, out := call(h, http.MethodPost, accounts, `{"accountId":"keep-sa"}`); code != http.StatusOK {
		t.Fatalf("create SA = %d %s", code, out)
	}

	code, keyOut := call(h, http.MethodPost, saPath+"/keys", "{}")
	if code != http.StatusOK {
		t.Fatalf("create key = %d %s", code, keyOut)
	}

	var key struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(keyOut), &key); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		label string
		path  string
		body  string
	}{
		{"project role", "/v1/projects/demo/roles/KeepRole", `{"etag":"QUJDREVGR0hJ"}`},
		{"org role", "/v1/organizations/1234/roles/KeepRole", `{"etag":"QUJDREVGR0hJ"}`},
		{"service account", saPath, `{"foo":"bar"}`},
		{"service account key", "/v1/" + key.Name, `{"foo":"bar"}`},
	} {
		delCode, delOut := call(h, http.MethodDelete, tc.path, tc.body)
		if delCode != http.StatusBadRequest || !strings.Contains(delOut, "INVALID_ARGUMENT") ||
			!strings.Contains(delOut, "Request body must be empty.") {
			t.Errorf("DELETE %s with body = %d %s, want 400 INVALID_ARGUMENT", tc.label, delCode, delOut)
		}

		getCode, getOut := call(h, http.MethodGet, tc.path, "")
		if getCode != http.StatusOK || strings.Contains(getOut, `"deleted":true`) {
			t.Errorf("GET %s after rejected DELETE = %d %s, want live 200", tc.label, getCode, getOut)
		}
	}

	for _, path := range []string{
		"/v1/projects/demo/roles/KeepRole",
		"/v1/organizations/1234/roles/KeepRole",
		"/v1/" + key.Name,
		saPath,
	} {
		if delCode, delOut := call(h, http.MethodDelete, path, ""); delCode != http.StatusOK {
			t.Errorf("DELETE %s with empty body = %d %s, want 200", path, delCode, delOut)
		}
	}
}

// TestRoleEtagAcceptsEquivalentBase64 pins GCP-061: role etags are proto bytes
// fields, so equivalent standard and URL-safe base64 encodings match on delete,
// undelete and patch while differing bytes or invalid base64 are rejected.
func TestRoleEtagAcceptsEquivalentBase64(t *testing.T) {
	h := iam.New(newDemoCloud().IAM)

	var roleID, tag, safe string
	for i := range 100 {
		id := fmt.Sprintf("EtagProbe_%d", i)
		code, out := call(h, http.MethodPost, "/v1/projects/demo/roles",
			`{"roleId":"`+id+`","role":{"title":"Reader","includedPermissions":["storage.objects.get"]}}`)
		if code != http.StatusOK {
			t.Fatalf("create %s = %d %s", id, code, out)
		}

		var r struct {
			Etag string `json:"etag"`
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}

		s := strings.NewReplacer("+", "-", "/", "_").Replace(r.Etag)
		if s != r.Etag {
			roleID, tag, safe = id, r.Etag, s
			break
		}
	}

	if roleID == "" {
		t.Fatal("could not find a role etag containing + or /")
	}

	rolePath := "/v1/projects/demo/roles/" + roleID

	for _, tc := range []struct{ label, method, path, body string }{
		{"delete", http.MethodDelete, rolePath + "?etag=not-valid!!!", ""},
		{"patch", http.MethodPatch, rolePath + "?updateMask=title", `{"title":"x","etag":"not-valid!!!"}`},
	} {
		code, out := call(h, tc.method, tc.path, tc.body)
		if code != http.StatusBadRequest || !strings.Contains(out, "INVALID_ARGUMENT") || !strings.Contains(out, "not-valid!!!") {
			t.Errorf("%s with a non-base64 etag = %d %s, want 400 INVALID_ARGUMENT naming the value", tc.label, code, out)
		}
	}

	if code, out := call(h, http.MethodDelete, rolePath+"?etag=c3RhbGU=", ""); code != http.StatusConflict {
		t.Errorf("DELETE stale etag = %d %s, want 409", code, out)
	}

	if code, out := call(h, http.MethodDelete, rolePath+"?etag="+url.QueryEscape(safe), ""); code != http.StatusOK {
		t.Fatalf("DELETE with URL-safe etag %q (std %q) = %d %s, want 200", safe, tag, code, out)
	}

	if code, out := call(h, http.MethodPost, rolePath+":undelete", `{"etag":"not-valid!!!"}`); code != http.StatusBadRequest ||
		!strings.Contains(out, "INVALID_ARGUMENT") {
		t.Errorf("undelete with a non-base64 etag = %d %s, want 400 INVALID_ARGUMENT", code, out)
	}

	if code, out := call(h, http.MethodPost, rolePath+":undelete", `{"etag":"`+safe+`"}`); code != http.StatusOK {
		t.Fatalf("undelete with URL-safe etag %q = %d %s, want 200", safe, code, out)
	}

	if code, out := call(h, http.MethodPatch, rolePath+"?updateMask=title", `{"title":"Updated","etag":"`+safe+`"}`); code != http.StatusOK {
		t.Fatalf("patch with URL-safe etag %q = %d %s, want 200", safe, code, out)
	}

	var updated struct {
		Etag string `json:"etag"`
	}
	if code, out := call(h, http.MethodGet, rolePath, ""); code != http.StatusOK || json.Unmarshal([]byte(out), &updated) != nil {
		t.Fatalf("get updated role = %d %s", code, out)
	}

	if code, out := call(h, http.MethodDelete, rolePath+"?etag="+url.QueryEscape(updated.Etag), ""); code != http.StatusOK {
		t.Fatalf("DELETE with percent-encoded standard etag %q = %d %s, want 200", updated.Etag, code, out)
	}
}

// call sends one request to h and returns the status and body.
func call(h http.Handler, method, path, body string) (code int, out string) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

	return rec.Code, rec.Body.String()
}

// newDemoCloud has the projects these tests create in.
func newDemoCloud() *gcpprovider.Provider {
	return cloudemu.NewGCP(config.WithGCPProjects("demo", strings.Repeat("a", 30), "415104041262", "example.com:my-project"))
}
