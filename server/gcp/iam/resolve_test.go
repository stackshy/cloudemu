package iam_test

import (
	"net/http"
	"testing"
)

const missingAccount = "missing@" + testProject + ".iam.gserviceaccount.com"

// TestWildcardMissNamesThePermission guards the 403 of a missing account under
// the "-" project: it names the permission the called method needs.
func TestWildcardMissNamesThePermission(t *testing.T) {
	svc := newSDKService(t)

	const account = "/v1/projects/-/serviceAccounts/" + missingAccount

	for _, tc := range []struct{ method, path, want string }{
		{http.MethodGet, "", "iam.serviceAccounts.get"},
		{http.MethodPatch, "", "iam.serviceAccounts.update"},
		{http.MethodPut, "", "iam.serviceAccounts.update"},
		{http.MethodDelete, "", "iam.serviceAccounts.delete"},
		{http.MethodPost, ":disable", "iam.serviceAccounts.disable"},
		{http.MethodPost, ":enable", "iam.serviceAccounts.enable"},
		{http.MethodPost, ":getIamPolicy", "iam.serviceAccounts.getIamPolicy"},
		{http.MethodPost, ":setIamPolicy", "iam.serviceAccounts.setIamPolicy"},
		{http.MethodPost, ":signBlob", "iam.serviceAccounts.signBlob"},
		{http.MethodPost, ":signJwt", "iam.serviceAccounts.signJwt"},
		{http.MethodPost, ":testIamPermissions", "iam.serviceAccounts.get"},
		{http.MethodPost, "/keys", "iam.serviceAccountKeys.create"},
		{http.MethodGet, "/keys", "iam.serviceAccountKeys.list"},
		{http.MethodGet, "/keys/k1", "iam.serviceAccountKeys.get"},
		{http.MethodDelete, "/keys/k1", "iam.serviceAccountKeys.delete"},
		{http.MethodPost, "/keys/k1:disable", "iam.serviceAccountKeys.disable"},
		{http.MethodPost, "/keys/k1:enable", "iam.serviceAccountKeys.enable"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			code, out := iamCall(t, svc, tc.method, account+tc.path, "", "")
			requirePermissionDenied(t, code, out, tc.want)
		})
	}
}

func requirePermissionDenied(t *testing.T, code int, out map[string]any, permission string) {
	t.Helper()

	body, _ := out["error"].(map[string]any)
	want := "Permission '" + permission + "' denied on resource (or it may not exist)."

	if code != http.StatusForbidden || body["status"] != "PERMISSION_DENIED" || body["message"] != want {
		t.Fatalf("got HTTP %d %v, want 403 PERMISSION_DENIED %q", code, out, want)
	}
}
