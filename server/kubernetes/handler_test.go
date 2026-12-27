package kubernetes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// TestFrontErrorBytes pins the Status bodies the front writes for a path that
// names no known cluster: the same bytes the data plane has always sent.
func TestFrontErrorBytes(t *testing.T) {
	h := k8sserver.New(k8s.NewAPIServer())

	tests := []struct{ path, message string }{
		{"/k8s/nope/api/v1/namespaces", "unknown cluster nope"},
		{"/k8s/", "cluster UID missing from path"},
		{"/api/v1/namespaces", "unknown cluster "},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, http.NoBody))

			want := `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","message":"` + tt.message +
				`","reason":"NotFound","code":404}` + "\n"
			if rec.Code != http.StatusNotFound || rec.Body.String() != want {
				t.Fatalf("got %d %q, want 404 %q", rec.Code, rec.Body.String(), want)
			}
		})
	}
}

// TestFrontOAuthIssuer checks the OpenShift OAuth metadata advertises the
// cluster's absolute URL, built from the request the front received.
func TestFrontOAuthIssuer(t *testing.T) {
	api := k8s.NewAPIServer()
	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	plain, _ := api.RegisterCluster()
	h := k8sserver.New(api)

	tests := []struct {
		name, uid, forwarded string
		code                 int
		issuer               string
	}{
		{"http", uid, "", http.StatusOK, "http://emu.test:4566/k8s/" + uid},
		{"behind a TLS proxy", uid, "https", http.StatusOK, "https://emu.test:4566/k8s/" + uid},
		{"not OpenShift", plain, "", http.StatusNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://emu.test:4566/k8s/"+tt.uid+"/.well-known/oauth-authorization-server", http.NoBody)
			if tt.forwarded != "" {
				req.Header.Set("X-Forwarded-Proto", tt.forwarded)
			}

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.code {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.code, rec.Body.String())
			}

			if tt.issuer == "" {
				return
			}

			var meta struct {
				Issuer        string `json:"issuer"`
				TokenEndpoint string `json:"token_endpoint"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
				t.Fatal(err)
			}

			if meta.Issuer != tt.issuer || meta.TokenEndpoint != tt.issuer+"/oauth/token" {
				t.Fatalf("issuer %q token %q, want %q", meta.Issuer, meta.TokenEndpoint, tt.issuer)
			}
		})
	}
}

// TestFrontOpenAPIWithoutCluster checks the OpenAPI v3 follow-ups that arrive
// without the /k8s/<uid> prefix are answered, with every served group listed.
func TestFrontOpenAPIWithoutCluster(t *testing.T) {
	h := k8sserver.New(k8s.NewAPIServer())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi/v3", http.NoBody))

	var root struct {
		Paths map[string]struct {
			ServerRelativeURL string `json:"serverRelativeURL"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &root); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d err %v: %s", rec.Code, err, rec.Body.String())
	}

	served := 0

	for _, g := range k8s.BuiltinDiscovery().Groups {
		for _, v := range g.Versions {
			served++

			p := "apis/" + g.Name + "/" + v.Version
			if g.Name == "" {
				p = "api/" + v.Version
			}

			if got := root.Paths[p].ServerRelativeURL; got != "/openapi/v3/"+p+"?hash=cloudemu" {
				t.Errorf("path %s: serverRelativeURL %q", p, got)
			}
		}
	}

	if len(root.Paths) != served {
		t.Errorf("%d paths, want %d", len(root.Paths), served)
	}
}
