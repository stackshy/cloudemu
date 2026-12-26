package iam_test

import (
	"net/http"
	"testing"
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
