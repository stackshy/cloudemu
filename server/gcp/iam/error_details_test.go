package iam_test

import (
	"net/http"
	"reflect"
	"testing"
)

func requireErrorInfo(t *testing.T, out map[string]any, reason string, metadata map[string]any) {
	t.Helper()

	body, _ := out["error"].(map[string]any)
	want := []any{map[string]any{
		"@type":    "type.googleapis.com/google.rpc.ErrorInfo",
		"reason":   reason,
		"domain":   "iam.googleapis.com",
		"metadata": metadata,
	}}

	if !reflect.DeepEqual(body["details"], want) {
		t.Fatalf("details = %v, want %v", body["details"], want)
	}
}

// requireResourceInfo checks the detail of an existing service account.
// https://github.com/hashicorp/terraform-provider-google/issues/19112
func requireResourceInfo(t *testing.T, out map[string]any, resource string) {
	t.Helper()

	body, _ := out["error"].(map[string]any)
	want := []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ResourceInfo", "resourceName": resource}}

	if !reflect.DeepEqual(body["details"], want) {
		t.Fatalf("details = %v, want %v", body["details"], want)
	}
}

// TestPermissionDeniedCarriesErrorInfo guards the google.rpc.ErrorInfo of the
// 403 answers. https://google.aip.dev/193
func TestPermissionDeniedCarriesErrorInfo(t *testing.T) {
	svc := newSDKService(t)

	const account = "/v1/projects/-/serviceAccounts/" + missingAccount

	for _, tc := range []struct{ method, path, body, permission string }{
		{http.MethodGet, account, "", "iam.serviceAccounts.get"},
		{http.MethodPost, account + ":generateAccessToken", `{"scope":["https://www.googleapis.com/auth/cloud-platform"]}`,
			"iam.serviceAccounts.getAccessToken"},
	} {
		code, out := iamCall(t, svc, tc.method, tc.path, tc.body, "")
		requirePermissionDenied(t, code, out, tc.permission)
		requireErrorInfo(t, out, "IAM_PERMISSION_DENIED", map[string]any{"permission": tc.permission})
	}
}

// TestAlreadyExistsCarriesErrorInfo guards the detail of the 409 answers: a
// ResourceInfo for a service account, an ErrorInfo for a custom role.
func TestAlreadyExistsCarriesErrorInfo(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "twice-sa")
	role := createMaskRole(t, svc, "projects/"+testProject)

	conflict := func(path, body string) map[string]any {
		code, out := iamCall(t, svc, http.MethodPost, path, body, "")
		if e, _ := out["error"].(map[string]any); code != http.StatusConflict || e["status"] != "ALREADY_EXISTS" {
			t.Fatalf("POST %s: HTTP %d %v, want 409 ALREADY_EXISTS", path, code, out)
		}

		return out
	}

	base := "/v1/projects/" + testProject
	requireResourceInfo(t, conflict(base+"/serviceAccounts", `{"accountId":"twice-sa"}`), sa.Name)
	requireErrorInfo(t, conflict(base+"/roles", `{"roleId":"maskRole","role":{"title":"r"}}`), "ALREADY_EXISTS",
		map[string]any{"resource": role})
}

// TestUndeleteOfRecreatedAccountCarriesErrorInfo covers the 409 of an undelete
// whose email a new account has taken.
func TestUndeleteOfRecreatedAccountCarriesErrorInfo(t *testing.T) {
	svc := newSDKService(t)
	old := newSA(t, svc, "again-sa")

	if _, err := svc.Projects.ServiceAccounts.Delete(old.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	newSA(t, svc, "again-sa")

	name := "projects/" + testProject + "/serviceAccounts/" + old.UniqueId

	code, out := iamCall(t, svc, http.MethodPost, "/v1/"+name+":undelete", `{}`, "")
	if code != http.StatusConflict {
		t.Fatalf("undelete: HTTP %d %v, want 409", code, out)
	}

	requireResourceInfo(t, out, name)
}
