package iam_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	iamv1 "google.golang.org/api/iam/v1"
)

// iamCall sends a raw JSON request to the server behind svc and returns the
// HTTP status and the decoded response. header is an optional "Name: value".
func iamCall(t *testing.T, svc *iamv1.Service, method, path, body, header string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, strings.TrimSuffix(svc.BasePath, "/")+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if name, value, ok := strings.Cut(header, ": "); ok {
		req.Header.Set(name, value)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}

	return resp.StatusCode, out
}

// requireErrorBody checks the google.rpc error of a raw response.
func requireErrorBody(t *testing.T, code int, out map[string]any, wantMessage string) {
	t.Helper()

	body, _ := out["error"].(map[string]any)
	if code != http.StatusBadRequest || body["status"] != "INVALID_ARGUMENT" || body["message"] != wantMessage {
		t.Fatalf("got HTTP %d %v, want 400 INVALID_ARGUMENT %q", code, out, wantMessage)
	}
}

func requireFieldNames(t *testing.T, out map[string]any, want ...string) {
	t.Helper()

	if got := slices.Sorted(maps.Keys(out)); !slices.Equal(got, want) {
		t.Fatalf("response fields = %v, want %v", got, want)
	}
}

// TestCreateReturnsOnlySelectedFields guards the fields system parameter: a key
// created with fields=name must not return its private key.
func TestCreateReturnsOnlySelectedFields(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "fields-sa")

	key, err := svc.Projects.ServiceAccounts.Keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Fields("name").Do()
	if err != nil || key.Name == "" {
		t.Fatalf("create key: %+v, %v", key, err)
	}

	if key.PrivateKeyData != "" || key.KeyType != "" {
		t.Fatalf("fields=name also returned privateKeyData (%d bytes) and keyType %q", len(key.PrivateKeyData), key.KeyType)
	}

	const project = "/v1/projects/" + testProject

	for _, tc := range []struct {
		name, path, body, header string
		want                     []string
	}{
		{"role", project + "/roles?fields=name", `{"roleId":"fieldsRole","role":{"title":"t"}}`, "", []string{"name"}},
		{"account", project + "/serviceAccounts?$fields=name,email", `{"accountId":"fields-two"}`, "", []string{"email", "name"}},
		{"header", project + "/serviceAccounts", `{"accountId":"fields-three"}`, "X-Goog-FieldMask: name", []string{"name"}},
		{"proto name", project + "/serviceAccounts?fields=unique_id", `{"accountId":"fields-four"}`, "", []string{"uniqueId"}},
		{"all", project + "/roles?fields=*", `{"roleId":"allRole","role":{"title":"t"}}`, "", []string{"etag", "name", "title"}},
		{"empty", project + "/roles?fields=", `{"roleId":"emptyRole","role":{"title":"t"}}`, "", []string{"etag", "name", "title"}},
		{"policy", "/v1/" + sa.Name + ":setIamPolicy?fields=etag", `{"policy":{"bindings":[]}}`, "", []string{"etag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := iamCall(t, svc, http.MethodPost, tc.path, tc.body, tc.header)
			if code != http.StatusOK {
				t.Fatalf("HTTP %d: %v", code, out)
			}

			requireFieldNames(t, out, tc.want...)
		})
	}
}

func TestListReturnsOnlySelectedFields(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "fields-sa")

	for _, expr := range []string{"accounts(email)", "accounts/email", "accounts.email"} {
		code, out := iamCall(t, svc, http.MethodGet, "/v1/projects/"+testProject+"/serviceAccounts?fields="+expr, "", "")
		if code != http.StatusOK {
			t.Fatalf("%s: HTTP %d: %v", expr, code, out)
		}

		requireFieldNames(t, out, "accounts")

		accounts, _ := out["accounts"].([]any)
		if len(accounts) != 1 {
			t.Fatalf("%s: accounts = %v", expr, out)
		}

		account, _ := accounts[0].(map[string]any)
		requireFieldNames(t, account, "email")

		if account["email"] != sa.Email {
			t.Fatalf("%s: email = %v", expr, account["email"])
		}
	}
}

// TestFieldsKeepsErrorsAndRejectsBadMask checks that an error is never
// filtered, and that a malformed selection fails before the call changes state.
func TestFieldsKeepsErrorsAndRejectsBadMask(t *testing.T) {
	svc := newSDKService(t)

	const accounts = "/v1/projects/" + testProject + "/serviceAccounts"

	code, out := iamCall(t, svc, http.MethodGet, "/v1/projects/"+testProject+"/roles/ghostRole?fields=name", "", "")
	if body, _ := out["error"].(map[string]any); code != http.StatusNotFound || body["status"] != "NOT_FOUND" {
		t.Fatalf("missing role = HTTP %d %v", code, out)
	}

	for _, mask := range []string{"name(", "name)"} {
		code, out = iamCall(t, svc, http.MethodPost, accounts+"?fields="+mask, `{"accountId":"bad-mask"}`, "")
		requireErrorBody(t, code, out, `Invalid field selection "`+mask+`".`)
	}

	if code, out = iamCall(t, svc, http.MethodGet, accounts, "", ""); code != http.StatusOK || len(out["accounts"].([]any)) != 0 {
		t.Fatalf("a rejected create stored the account: HTTP %d %v", code, out)
	}
}
