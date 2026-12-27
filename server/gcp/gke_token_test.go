package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// TestGKEClusterTakesIssuedAccessToken signs in with a service-account key the
// way gke-gcloud-auth-plugin does and calls a GKE cluster's data plane with
// the access token.
func TestGKEClusterTakesIssuedAccessToken(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(authProject), config.WithProjectID(authProject), config.WithEnforceAuth())
	verifiers := &kubeserver.Verifiers{}

	api := k8s.NewAPIServer()
	uid, _ := api.RegisterCluster()
	api.SetClusterOwner(uid, k8sdriver.DistributionGKE, "gke-1")

	d := gcpserver.DriversFrom(cloud)
	d.AdminToken = adminBearer
	d.K8sVerifiers = verifiers
	d.K8sAPI = api

	env := &authEnv{t: t, cloud: cloud, ts: httptest.NewServer(gcpserver.New(d))}
	t.Cleanup(env.ts.Close)

	keyJSON, _ := env.createKeyFile()

	tok, err := env.accessToken(keyJSON)
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	kube := httptest.NewServer(kubeserver.NewServer(api, kubeserver.Access{EnforceAuth: true, Verifiers: verifiers}))
	t.Cleanup(kube.Close)

	for _, c := range []struct {
		token string
		want  int
	}{
		{tok.AccessToken, http.StatusOK},
		{"ya29.not-issued", http.StatusUnauthorized},
		// The GCP authenticator takes the serve admin token, as every GCP API does.
		{adminBearer, http.StatusOK},
	} {
		// A Kubernetes server with the same verifiers, and the GCP port itself.
		for _, base := range []string{kube.URL, env.ts.URL} {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/k8s/"+uid+"/api/v1/namespaces", http.NoBody)
			req.Header.Set("Authorization", "Bearer "+c.token)

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}

			_ = resp.Body.Close()

			if resp.StatusCode != c.want {
				t.Fatalf("token %.12s: status %d, want %d", c.token, resp.StatusCode, c.want)
			}
		}
	}
}
