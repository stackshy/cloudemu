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
