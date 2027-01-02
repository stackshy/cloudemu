package iam_test

import (
	"fmt"
	"net/http"
	"testing"
)

// TestServiceAccountListPageSizeLimits pins the documented default of 20 and
// maximum of 100 accounts per page.
func TestServiceAccountListPageSizeLimits(t *testing.T) {
	svc := newSDKService(t)

	for i := range 101 {
		newSA(t, svc, fmt.Sprintf("reader-%03d", i))
	}

	for _, tc := range []struct{ size, want int64 }{{0, 20}, {5, 5}, {100, 100}, {101, 100}, {5000, 100}} {
		call := svc.Projects.ServiceAccounts.List("projects/" + testProject)
		if tc.size != 0 {
			call = call.PageSize(tc.size)
		}

		res, err := call.Do()
		if err != nil {
			t.Fatalf("pageSize %d: %v", tc.size, err)
		}

		if int64(len(res.Accounts)) != tc.want || res.NextPageToken == "" {
			t.Errorf("pageSize %d: %d accounts, token %q; want %d and a token", tc.size, len(res.Accounts), res.NextPageToken, tc.want)
		}
	}
}

// pagedCalls are the paginated IAM methods. Each builder returns the
// request for a raw page size and a page token.
func pagedCalls() map[string]func(size, token string) (method, path, body string) {
	get := func(path string) func(size, token string) (string, string, string) {
		return func(size, token string) (string, string, string) {
			return http.MethodGet, path + "?pageSize=" + size + "&pageToken=" + token, ""
		}
	}
	post := func(path string) func(size, token string) (string, string, string) {
		return func(size, token string) (string, string, string) {
			return http.MethodPost, path, `{"fullResourceName":"//cloudresourcemanager.googleapis.com/projects/` + testProject +
				`","pageSize":` + size + `,"pageToken":"` + token + `"}`
		}
	}

	return map[string]func(size, token string) (string, string, string){
		"accounts":             get("/v1/projects/" + testProject + "/serviceAccounts"),
		"project roles":        get("/v1/projects/" + testProject + "/roles"),
		"organization roles":   get("/v1/organizations/123/roles"),
		"predefined roles":     get("/v1/roles"),
		"grantable roles":      post("/v1/roles:queryGrantableRoles"),
		"testable permissions": post("/v1/permissions:queryTestablePermissions"),
	}
}

func TestNegativePageSizeIsRejected(t *testing.T) {
	svc := newSDKService(t)

	for name, request := range pagedCalls() {
		t.Run(name, func(t *testing.T) {
			method, path, body := request("-1", "")
			code, out := iamCall(t, svc, method, path, body, "")
			requireErrorBody(t, code, out, "Invalid value for page_size: -1. It must not be negative.")

			method, path, body = request("0", "")
			if code, out = iamCall(t, svc, method, path, body, ""); code != http.StatusOK {
				t.Fatalf("pageSize 0 = HTTP %d %v", code, out)
			}
		})
	}

	for _, size := range []string{"abc", "1.5", "2147483648"} {
		code, out := iamCall(t, svc, http.MethodGet, "/v1/roles?pageSize="+size, "", "")
		requireErrorBody(t, code, out, `Invalid value at 'page_size' (TYPE_INT32), "`+size+`"`)
	}
}

func TestInvalidPageTokenIsRejected(t *testing.T) {
	svc := newSDKService(t)

	// Not base64, not a number, a negative offset, the first page (never
	// issued as a token), and an offset in a form the server does not emit.
	tokens := []string{"not-a-token!", "aGVsbG8=", "LTE=", "MA==", "KzE="}

	for name, request := range pagedCalls() {
		t.Run(name, func(t *testing.T) {
			for _, token := range tokens {
				method, path, body := request("1", token)
				code, out := iamCall(t, svc, method, path, body, "")
				requireErrorBody(t, code, out, `Invalid value for page_token: "`+token+`".`)
			}
		})
	}
}
