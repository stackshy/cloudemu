package iam_test

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

// roleLists are the paths of the methods that list roles with query parameters.
func roleLists() []string {
	return []string{"/v1/roles", "/v1/projects/" + testProject + "/roles", "/v1/organizations/475012345678/roles"}
}

// TestInvalidShowDeletedIsRejected pins GCP-078.
func TestInvalidShowDeletedIsRejected(t *testing.T) {
	svc := newSDKService(t)

	for _, path := range roleLists() {
		code, out := iamCall(t, svc, http.MethodGet, path+"?pageSize=1&showDeleted=sometimes", "", "")
		requireErrorBody(t, code, out, `Invalid value at 'show_deleted' (TYPE_BOOL), "sometimes"`)

		for _, value := range []string{"true", "false", "True", "1", ""} {
			if code, out = iamCall(t, svc, http.MethodGet, path+"?pageSize=1&showDeleted="+value, "", ""); code != http.StatusOK {
				t.Errorf("%s showDeleted=%q = HTTP %d %v", path, value, code, out)
			}
		}
	}
}

// TestInvalidRoleViewIsRejected pins GCP-077.
func TestInvalidRoleViewIsRejected(t *testing.T) {
	svc := newSDKService(t)
	want := `Invalid value at 'view' (type.googleapis.com/google.iam.admin.v1.RoleView), "DETAILS"`

	for _, path := range roleLists() {
		code, out := iamCall(t, svc, http.MethodGet, path+"?pageSize=1&view=DETAILS", "", "")
		requireErrorBody(t, code, out, want)

		for _, view := range []string{"BASIC", "FULL", ""} {
			if code, out = iamCall(t, svc, http.MethodGet, path+"?pageSize=1&view="+view, "", ""); code != http.StatusOK {
				t.Errorf("%s view=%q = HTTP %d %v", path, view, code, out)
			}
		}
	}

	query := func(view string) (int, map[string]any) {
		return iamCall(t, svc, http.MethodPost, "/v1/roles:queryGrantableRoles",
			`{"fullResourceName":"//cloudresourcemanager.googleapis.com/projects/`+testProject+`","pageSize":1,"view":"`+view+`"}`, "")
	}

	code, out := query("DETAILS")
	requireErrorBody(t, code, out, want)

	if code, out = query("FULL"); code != http.StatusOK {
		t.Errorf("queryGrantableRoles view FULL = HTTP %d %v", code, out)
	}
}

// TestPageTokenIsBoundToItsRequest pins GCP-081: a page token continues only
// the list it came from, though the page size may change.
func TestPageTokenIsBoundToItsRequest(t *testing.T) {
	svc := newSDKService(t)
	other := "projects/other-project"

	for _, parent := range []string{"projects/" + testProject, other} {
		for i := range 3 {
			if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
				RoleId: fmt.Sprintf("paged_%d", i),
				Role:   &iamv1.Role{Title: "paged", IncludedPermissions: []string{"storage.buckets.get"}},
			}).Do(); err != nil {
				t.Fatalf("create role: %v", err)
			}

			if _, err := svc.Projects.ServiceAccounts.Create(parent, &iamv1.CreateServiceAccountRequest{
				AccountId: fmt.Sprintf("paged-%d", i),
			}).Do(); err != nil {
				t.Fatalf("create account: %v", err)
			}
		}
	}

	get := func(path string) func(string) (int, map[string]any) {
		return func(params string) (int, map[string]any) {
			return iamCall(t, svc, http.MethodGet, path+"?"+params, "", "")
		}
	}

	// Each case lists with from, then sends its token to a request that differs.
	project := "/v1/projects/" + testProject
	for _, tc := range []struct {
		name     string
		from, to func(string) (int, map[string]any)
		params   string // extra parameters of the second request
	}{
		{"predefined roles view", get("/v1/roles"), get("/v1/roles"), "&view=FULL"},
		{"project roles view", get(project + "/roles"), get(project + "/roles"), "&view=FULL"},
		{"project roles showDeleted", get(project + "/roles"), get(project + "/roles"), "&showDeleted=true"},
		{"another project's roles", get(project + "/roles"), get("/v1/" + other + "/roles"), ""},
		{"predefined to project roles", get("/v1/roles"), get(project + "/roles"), ""},
		{"another project's accounts", get(project + "/serviceAccounts"), get("/v1/" + other + "/serviceAccounts"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := tc.from("pageSize=1")
			token, _ := out["nextPageToken"].(string)

			if code != http.StatusOK || token == "" {
				t.Fatalf("first page = HTTP %d %v", code, out)
			}

			query := "pageToken=" + url.QueryEscape(token)

			code, out = tc.to("pageSize=1&" + query + tc.params)
			requireErrorBody(t, code, out, fmt.Sprintf(
				"Invalid value for page_token: %q. Except for page_size, all arguments must match the call that returned the token.", token))

			if code, out = tc.from("pageSize=2&" + query); code != http.StatusOK {
				t.Errorf("same list with another page size = HTTP %d %v", code, out)
			}
		})
	}

	post := func(path, resource, token, extra string) (int, map[string]any) {
		return iamCall(t, svc, http.MethodPost, path, `{"fullResourceName":"//cloudresourcemanager.googleapis.com/`+resource+
			`","pageSize":1,"pageToken":"`+token+`"`+extra+`}`, "")
	}

	for _, path := range []string{"/v1/roles:queryGrantableRoles", "/v1/permissions:queryTestablePermissions"} {
		_, out := post(path, "projects/"+testProject, "", "")
		token, _ := out["nextPageToken"].(string)

		if code, got := post(path, other, token, ""); code != http.StatusBadRequest {
			t.Errorf("%s with another resource's token = HTTP %d %v", path, code, got)
		}

		if code, got := post(path, "projects/"+testProject, token, ""); code != http.StatusOK {
			t.Errorf("%s with its own token = HTTP %d %v", path, code, got)
		}
	}

	_, out := post("/v1/roles:queryGrantableRoles", "projects/"+testProject, "", "")
	token, _ := out["nextPageToken"].(string)

	if code, got := post("/v1/roles:queryGrantableRoles", "projects/"+testProject, token, `,"view":"FULL"`); code != http.StatusBadRequest {
		t.Errorf("queryGrantableRoles with another view's token = HTTP %d %v", code, got)
	}
}

// TestMalformedFullResourceNameIsRejected pins GCP-080.
func TestMalformedFullResourceNameIsRejected(t *testing.T) {
	svc := newSDKService(t)

	for _, path := range []string{"/v1/roles:queryGrantableRoles", "/v1/permissions:queryTestablePermissions"} {
		call := func(name string) (int, map[string]any) {
			return iamCall(t, svc, http.MethodPost, path, `{"fullResourceName":"`+name+`","pageSize":1}`, "")
		}

		for _, name := range []string{
			"not-a-resource",
			"projects/" + testProject,
			"cloudresourcemanager.googleapis.com/projects/" + testProject,
			"https://cloudresourcemanager.googleapis.com/projects/" + testProject,
			"//projects/" + testProject,
			"//cloudresourcemanager.googleapis.com",
			"//cloudresourcemanager.googleapis.com/",
			"//cloudresourcemanager.googleapis.com/projects",
			"//cloudresourcemanager.googleapis.com/projects/",
			"//compute.googleapis.com/projects//zones/z/instances/i",
			"///projects/" + testProject,
		} {
			code, out := call(name)
			requireErrorBody(t, code, out, `Invalid value for full_resource_name: "`+name+`". It must be a full resource name, `+
				"for example //cloudresourcemanager.googleapis.com/projects/my-project.")
		}

		for _, name := range []string{
			"//cloudresourcemanager.googleapis.com/projects/example.com:my-project",
			"//cloudresourcemanager.googleapis.com/organizations/123",
			"//cloudbilling.googleapis.com/billingAccounts/012345-567890-ABCDEF",
			"//storage.googleapis.com/projects/_/buckets/media/objects/a//b.txt",
			"//iap.googleapis.com/projects/123/iap_web/compute/services/web",
		} {
			if code, out := call(name); code != http.StatusOK {
				t.Errorf("%s %s = HTTP %d %v", path, name, code, out)
			}
		}
	}
}
