package iam_test

import (
	"net/http"
	"testing"
)

// TestEnumFieldsAcceptNumbers guards the ProtoJSON rule that an enum field may
// hold the name or the number of a value.
func TestEnumFieldsAcceptNumbers(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "enum-sa")

	const roles = "/v1/projects/" + testProject + "/roles"

	for _, tc := range []struct {
		id, stage string
		want      any
	}{
		{"alpha", "0", nil}, // Google omits the ALPHA stage.
		{"beta", "1", "BETA"},
		{"ga", "2", "GA"},
		{"deprecated", "4", "DEPRECATED"},
		{"disabled", "5", "DISABLED"},
		{"eap", "6", "EAP"},
		{"float", "2.0", "GA"},
		{"named", `"GA"`, "GA"},
		{"null", "null", nil},
	} {
		body := `{"roleId":"role_` + tc.id + `","role":{"title":"r","includedPermissions":["storage.objects.get"],"stage":` + tc.stage + `}}`

		code, out := iamCall(t, svc, http.MethodPost, roles, body, "")
		if code != http.StatusOK || out["stage"] != tc.want {
			t.Errorf("create with stage %s: HTTP %d %v, want stage %v", tc.stage, code, out, tc.want)
		}
	}

	code, out := iamCall(t, svc, http.MethodPatch, roles+"/role_ga?updateMask=stage", `{"stage":5}`, "")
	if code != http.StatusOK || out["stage"] != "DISABLED" {
		t.Errorf("patch with stage 5: HTTP %d %v", code, out)
	}

	keys := "/v1/" + sa.Name + "/keys"

	for _, body := range []string{`{"keyAlgorithm":0}`, `{"keyAlgorithm":2,"privateKeyType":2}`, `{"key_algorithm":2,"private_key_type":0}`} {
		code, out := iamCall(t, svc, http.MethodPost, keys, body, "")
		if code != http.StatusOK || out["keyAlgorithm"] != "KEY_ALG_RSA_2048" || out["privateKeyType"] != "TYPE_GOOGLE_CREDENTIALS_FILE" {
			t.Errorf("create key %s: HTTP %d %v", body, code, out["error"])
		}
	}

	// The numbers of the values cloudemu does not support get the answer of their names.
	for _, body := range []string{`{"keyAlgorithm":1}`, `{"keyAlgorithm":"KEY_ALG_RSA_1024"}`, `{"privateKeyType":1}`} {
		if code, out := iamCall(t, svc, http.MethodPost, keys, body, ""); code != http.StatusNotImplemented {
			t.Errorf("create key %s: HTTP %d %v, want 501", body, code, out["error"])
		}
	}

	query := `{"fullResourceName":"//cloudresourcemanager.googleapis.com/projects/` + testProject + `","pageSize":1,"view":1}`

	code, out = iamCall(t, svc, http.MethodPost, "/v1/roles:queryGrantableRoles", query, "")
	if code != http.StatusOK {
		t.Fatalf("queryGrantableRoles with view 1: HTTP %d %v", code, out)
	}

	if first := out["roles"].([]any)[0].(map[string]any); first["includedPermissions"] == nil {
		t.Errorf("view 1 (FULL) returned a role without permissions: %v", first)
	}
}

// TestEnumFieldsRejectUnknownNumbers covers the numbers an enum does not
// define, and the JSON values that are not an enum value at all.
func TestEnumFieldsRejectUnknownNumbers(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "enum-sa")

	role := func(stage string) string {
		return `{"roleId":"badStage","role":{"title":"r","stage":` + stage + `}}`
	}

	const roles = "/v1/projects/" + testProject + "/roles"

	for _, tc := range []struct{ path, body, want string }{
		{roles, role("3"), "Invalid value for stage: 3"},
		{roles, role("-1"), "Invalid value for stage: -1"},
		{roles, role("1.5"), "could not parse JSON body: json: cannot unmarshal number 1.5 into Go struct field role.role.stage of type int32"},
		{roles, role("4294967298"), "could not parse JSON body: json: cannot unmarshal number 4294967298 into Go struct field role.role.stage of type int32"},
		{"/v1/" + sa.Name + "/keys", `{"keyAlgorithm":9}`, "Invalid value for keyAlgorithm: 9"},
		{"/v1/" + sa.Name + "/keys", `{"privateKeyType":9}`, "Invalid value for privateKeyType: 9"},
	} {
		code, out := iamCall(t, svc, http.MethodPost, tc.path, tc.body, "")
		requireErrorBody(t, code, out, tc.want)
	}

	if code, out := iamCall(t, svc, http.MethodPost, roles, role("true"), ""); code != http.StatusBadRequest {
		t.Errorf("stage true: HTTP %d %v, want 400", code, out)
	}
}
