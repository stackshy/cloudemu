package iam_test

import (
	"net/http"
	"reflect"
	"testing"
)

// TestUnknownBodyFieldsAreRejected guards the ProtoJSON rule that a parser
// rejects unknown fields, on every IAM method with a request body.
func TestUnknownBodyFieldsAreRejected(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "strict-sa")
	role := createMaskRole(t, svc, "projects/"+testProject)

	const project = "/v1/projects/" + testProject

	unknown := func(name string) string {
		return `Invalid JSON payload received. Unknown name "` + name + `": Cannot find field.`
	}

	for _, tc := range []struct{ name, method, path, body, want string }{
		{"account", http.MethodPost, project + "/serviceAccounts",
			`{"accountId":"typo-sa","serviceAccount":{"displayNmae":"x"}}`,
			`Invalid JSON payload received. Unknown name "displayNmae" at 'service_account': Cannot find field.`},
		{"account id", http.MethodPost, project + "/serviceAccounts", `{"acountId":"typo-sa"}`, unknown("acountId")},
		{"letter case", http.MethodPost, project + "/serviceAccounts", `{"accountid":"typo-sa"}`, unknown("accountid")},
		{"patch account", http.MethodPatch, "/v1/" + sa.Name, `{"updateMsk":"description"}`, unknown("updateMsk")},
		{"update account", http.MethodPut, "/v1/" + sa.Name, `{"displayNmae":"x"}`, unknown("displayNmae")},
		{"role", http.MethodPost, project + "/roles", `{"roleId":"typoRole","role":{"includedPermisions":[]}}`,
			`Invalid JSON payload received. Unknown name "includedPermisions" at 'role': Cannot find field.`},
		{"patch role", http.MethodPatch, "/v1/" + role, `{"titel":"x"}`, unknown("titel")},
		{"undelete role", http.MethodPost, "/v1/" + role + ":undelete", `{"etga":"x"}`, unknown("etga")},
		{"key", http.MethodPost, "/v1/" + sa.Name + "/keys", `{"keyAlgoritm":"KEY_ALG_RSA_2048"}`, unknown("keyAlgoritm")},
		{"testIamPermissions", http.MethodPost, "/v1/" + sa.Name + ":testIamPermissions", `{"permision":[]}`, unknown("permision")},
		{"generateAccessToken", http.MethodPost, "/v1/" + sa.Name + ":generateAccessToken", `{"scopes":[]}`, unknown("scopes")},
		{"signBlob", http.MethodPost, "/v1/" + sa.Name + ":signBlob", `{"payloda":"aGk="}`, unknown("payloda")},
		{"signJwt", http.MethodPost, "/v1/" + sa.Name + ":signJwt", `{"payloda":"{}"}`, unknown("payloda")},
		{"grantable roles", http.MethodPost, "/v1/roles:queryGrantableRoles", `{"resource":"x"}`, unknown("resource")},
		{"testable permissions", http.MethodPost, "/v1/permissions:queryTestablePermissions", `{"view":"FULL"}`, unknown("view")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := iamCall(t, svc, tc.method, tc.path, tc.body, "")
			requireErrorBody(t, code, out, tc.want)
		})
	}

	list, err := svc.Projects.ServiceAccounts.List("projects/" + testProject).Do()
	if err != nil || len(list.Accounts) != 1 {
		t.Fatalf("rejected creates stored an account: %+v, %v", list, err)
	}
}

// TestDocumentedBodyFormsAreAccepted covers the ProtoJSON forms a strict parser
// must keep accepting: every documented field, the original proto field names,
// null values, and bodies a method allows to be empty.
func TestDocumentedBodyFormsAreAccepted(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "forms-sa")
	role := createMaskRole(t, svc, "projects/"+testProject)

	const project = "/v1/projects/" + testProject

	code, out := iamCall(t, svc, http.MethodPost, project+"/serviceAccounts",
		`{"account_id":"proto-names","service_account":{"display_name":"Job account"}}`, "")
	if code != http.StatusOK || out["displayName"] != "Job account" {
		t.Fatalf("proto field names: HTTP %d %v", code, out)
	}

	if _, err := svc.Projects.Roles.Delete(role).Do(); err != nil {
		t.Fatalf("delete role: %v", err)
	}

	for _, tc := range []struct{ name, method, path, body string }{
		{"null field", http.MethodPost, project + "/serviceAccounts", `{"accountId":"null-sa","serviceAccount":null}`},
		{"whole account", http.MethodPatch, "/v1/" + sa.Name, `{"serviceAccount":{"name":"n","projectId":"p","uniqueId":"1","email":"e",` +
			`"displayName":"d","etag":"AA==","description":"x","oauth2ClientId":"1","disabled":true},"updateMask":"displayName"}`},
		{"undelete role without body", http.MethodPost, "/v1/" + role + ":undelete", ""},
		{"whole role", http.MethodPatch, "/v1/" + role, `{"name":"n","title":"t","description":"d","includedPermissions":[],"stage":"GA","deleted":true}`},
		{"key without body", http.MethodPost, "/v1/" + sa.Name + "/keys", ""},
		{"signBlob delegates", http.MethodPost, "/v1/" + sa.Name + ":signBlob", `{"delegates":[],"payload":"aGk="}`},
		{"signJwt delegates", http.MethodPost, "/v1/" + sa.Name + ":signJwt", `{"delegates":[],"payload":"{}"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, out := iamCall(t, svc, tc.method, tc.path, tc.body, ""); code != http.StatusOK {
				t.Fatalf("HTTP %d: %v", code, out)
			}
		})
	}

	// generateAccessToken has no token store here; it must get past the body.
	if code, out := iamCall(t, svc, http.MethodPost, "/v1/"+sa.Name+":generateAccessToken",
		`{"delegates":[],"scope":["https://www.googleapis.com/auth/cloud-platform"],"lifetime":"60s"}`, ""); code == http.StatusBadRequest {
		t.Fatalf("generateAccessToken rejected a documented body: %v", out)
	}

	code, out = iamCall(t, svc, http.MethodPost, project+"/serviceAccounts", `{"accountId":"both-a","account_id":"both-b"}`, "")
	requireErrorBody(t, code, out, `Invalid JSON payload received. The field "accountId" is set more than once.`)
}

// TestTestIamPermissionsMalformedBodyStatus guards the canonical status of a
// permissions field that is not an array.
func TestTestIamPermissionsMalformedBodyStatus(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "json-sa")

	for _, body := range []string{`{"permissions":"iam.serviceAccounts.get"}`, `{"permissions":`, `[]`} {
		code, out := iamCall(t, svc, http.MethodPost, "/v1/"+sa.Name+":testIamPermissions", body, "")
		if e, _ := out["error"].(map[string]any); code != http.StatusBadRequest || e["status"] != "INVALID_ARGUMENT" {
			t.Errorf("body %s: HTTP %d %v, want 400 INVALID_ARGUMENT", body, code, out)
		}
	}
}

// TestBodyFieldsAcceptProtoNames guards the ProtoJSON rule that a field may use
// its original proto name, on the create methods.
func TestBodyFieldsAcceptProtoNames(t *testing.T) {
	svc := newSDKService(t)

	const project = "/v1/projects/" + testProject

	code, out := iamCall(t, svc, http.MethodPost, project+"/roles",
		`{"role_id":"protoNames","role":{"title":"Reader","included_permissions":["storage.objects.get"]}}`, "")
	if code != http.StatusOK || !reflect.DeepEqual(out["includedPermissions"], []any{"storage.objects.get"}) {
		t.Errorf("create role: HTTP %d %v, want its permission", code, out)
	}

	code, out = iamCall(t, svc, http.MethodPost, project+"/serviceAccounts",
		`{"account_id":"proto-sa","service_account":{"display_name":"Worker"}}`, "")
	if code != http.StatusOK || out["displayName"] != "Worker" {
		t.Fatalf("create account: HTTP %d %v", code, out)
	}

	// Honoring key_algorithm means refusing the 1024-bit keys cloudemu does not issue.
	code, out = iamCall(t, svc, http.MethodPost, "/v1/"+out["name"].(string)+"/keys", `{"key_algorithm":"KEY_ALG_RSA_1024"}`, "")
	if code != http.StatusNotImplemented {
		t.Errorf("create key: HTTP %d %v, want 501", code, out)
	}
}
