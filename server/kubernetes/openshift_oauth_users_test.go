package kubernetes_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestOAuthWrongPasswordMintsNothing: the authorize endpoint challenges a wrong
// password again, and the token endpoint gives nobody a token without a code.
func TestOAuthWrongPasswordMintsNothing(t *testing.T) {
	base := openshiftBase(t)
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	for _, tt := range []struct {
		user, password string
		status         int
	}{
		{"developer", "any-password", http.StatusFound},
		{"developer", "wrong", http.StatusUnauthorized},
		{"developer", "", http.StatusUnauthorized},
		{"nobody", "any-password", http.StatusUnauthorized},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			base+"/oauth/authorize?client_id=openshift-challenging-client&response_type=token", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}

		req.SetBasicAuth(tt.user, tt.password)

		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		_ = resp.Body.Close()

		if resp.StatusCode != tt.status || strings.Contains(resp.Header.Get("Location"), "access_token") != (tt.status == http.StatusFound) {
			t.Errorf("%s with %q = %d, Location %q, want %d", tt.user, tt.password, resp.StatusCode, resp.Header.Get("Location"), tt.status)
		}

		if tt.status == http.StatusUnauthorized && !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("%s with %q: no Basic challenge", tt.user, tt.password)
		}
	}

	for grant, want := range map[string]string{
		"client_credentials": "unsupported_grant_type", "password": "unsupported_grant_type", "": "invalid_request",
	} {
		resp, err := hc.PostForm(base+"/oauth/token", url.Values{"grant_type": {grant}})
		if err != nil {
			t.Fatal(err)
		}

		var out map[string]any

		mustDecode(t, resp.Body, &out)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusBadRequest || out["error"] != want || out["access_token"] != nil {
			t.Errorf("grant %q = %d %v, want 400 %s", grant, resp.StatusCode, out, want)
		}
	}
}
