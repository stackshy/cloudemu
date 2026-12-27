package gcp_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// The token endpoint needs at least one scope, and every scope must exist.
func TestTokenEndpointScopes(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()

	for _, tc := range []struct {
		name  string
		scope any
		ok    bool
	}{
		{"cloud-platform", cloudScope, true},
		{"several", "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/devstorage.read_only", true},
		{"outside auth/", "https://www.google.com/m8/feeds/", true},
		{"earth engine", "https://www.googleapis.com/auth/earthengine https://www.googleapis.com/auth/earthengine.readonly", true},
		{"gemini retriever", "https://www.googleapis.com/auth/generative-language.retriever", true},
		{"missing", nil, false},
		{"empty", "", false},
		{"blank", " ", false},
		{"unknown", "https://www.googleapis.com/auth/not-a-real-scope", false},
		{"placeholder", "https://www.googleapis.com/auth/somescope", false},
		{"one unknown", cloudScope + " https://www.googleapis.com/auth/not-a-real-scope", false},
		{"comma-separated", cloudScope + ",https://www.googleapis.com/auth/compute", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertion := signClaims(t, keyJSON, func(c map[string]any) {
				c["aud"] = env.ts.URL + "/token"
				if tc.scope != nil {
					c["scope"] = tc.scope
				}
			})

			resp, err := env.ts.Client().PostForm(env.ts.URL+"/token", url.Values{
				"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			var got map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}

			if tc.ok {
				if resp.StatusCode != http.StatusOK || got["access_token"] == nil {
					t.Fatalf("exchange = %d %v, want a token", resp.StatusCode, got)
				}

				return
			}

			if resp.StatusCode != http.StatusBadRequest || got["error"] != "invalid_scope" ||
				got["error_description"] != "Invalid OAuth scope or ID token audience provided." {
				t.Fatalf("exchange = %d %v, want 400 invalid_scope", resp.StatusCode, got)
			}
		})
	}
}
