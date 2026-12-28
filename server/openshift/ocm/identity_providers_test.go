package ocm_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	ocmprovider "github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
)

// TestIdentityProviderRequests runs the requests `rosa create idp`, `rosa list
// idps` and the rhcs Terraform provider send. No answer holds a secret.
func TestIdentityProviderRequests(t *testing.T) {
	srv := httptest.NewServer(ocmserver.New(ocmprovider.New(config.NewOptions())))
	t.Cleanup(srv.Close)

	type object struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Total    int    `json:"total"`
		HTPasswd struct {
			Users struct {
				Href string `json:"href"`
			} `json:"users"`
		} `json:"htpasswd"`
		GitHub map[string]any `json:"github"`
	}

	call := func(method, path, body string, status int) (out object) {
		t.Helper()

		r := do(t, method, srv.URL+path, body)
		if r.status != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, r.status, r.body, status)
		}

		if strings.Contains(r.body, "s3cret") || strings.Contains(r.body, "$2a$") {
			t.Errorf("%s %s returns a secret: %s", method, path, r.body)
		}

		if r.body != "" {
			mustJSON(t, r.body, &out)
		}

		return out
	}

	cluster := call(http.MethodPost, clustersPath, `{"name":"idps"}`, http.StatusCreated)
	idps := clustersPath + "/" + cluster.ID + "/identity_providers"

	dev := call(http.MethodPost, idps, `{"type":"HTPasswdIdentityProvider","name":"dev","htpasswd":{"users":{"items":[`+
		`{"username":"alice","password":"s3cret"}]}}}`, http.StatusCreated)
	if dev.Kind != "IdentityProvider" || dev.Name != "dev" || dev.HTPasswd.Users.Href != idps+"/"+dev.ID+"/htpasswd_users" {
		t.Errorf("created = %+v", dev)
	}

	gh := call(http.MethodPost, idps, `{"type":"GithubIdentityProvider","name":"gh","github":{"client_id":"c","client_secret":"s3cret"}}`,
		http.StatusCreated)
	if got := call(http.MethodGet, idps+"/"+gh.ID, "", http.StatusOK); got.GitHub["client_id"] != "c" {
		t.Errorf("GitHub provider = %+v", got)
	}

	call(http.MethodPost, idps, `{"type":"Nonsense","name":"q"}`, http.StatusBadRequest)

	if list := call(http.MethodGet, idps, "", http.StatusOK); list.Kind != "IdentityProviderList" || list.Total != 2 {
		t.Errorf("list = %+v", list)
	}

	users := dev.HTPasswd.Users.Href

	bob := call(http.MethodPost, users, `{"username":"bob","password":"s3cret"}`, http.StatusCreated)
	if bob.Kind != "HTPasswdUser" || bob.Username != "bob" {
		t.Errorf("user = %+v", bob)
	}

	call(http.MethodPost, users, `{"username":"bob","password":"s3cret"}`, http.StatusConflict)
	call(http.MethodPatch, users+"/"+bob.ID, `{"password":"s3cret-2"}`, http.StatusOK)

	if got := call(http.MethodGet, users+"/"+bob.ID, "", http.StatusOK); got.Username != "bob" {
		t.Errorf("user = %+v", got)
	}

	if list := call(http.MethodGet, users, "", http.StatusOK); list.Kind != "HTPasswdUserList" || list.Total != 2 {
		t.Errorf("users = %+v", list)
	}

	call(http.MethodDelete, users+"/"+bob.ID, "", http.StatusNoContent)
	call(http.MethodGet, users+"/"+bob.ID, "", http.StatusNotFound)
	call(http.MethodPut, users, "", http.StatusMethodNotAllowed)
	call(http.MethodDelete, idps+"/"+dev.ID, "", http.StatusNoContent)
	call(http.MethodGet, idps+"/"+dev.ID, "", http.StatusNotFound)
	call(http.MethodPatch, idps+"/"+gh.ID, "{}", http.StatusMethodNotAllowed)
	call(http.MethodGet, clustersPath+"/none/identity_providers", "", http.StatusNotFound)
}
