package kubernetes_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

func TestClusterTokenMintedAtRegister(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uidA, _ := api.RegisterCluster()
	uidB, _ := api.RegisterCluster()

	tokenA, tokenB := api.ClusterToken(uidA), api.ClusterToken(uidB)

	assert.True(t, strings.HasPrefix(tokenA, "cloudemu-k8s-"), "token %q", tokenA)
	assert.NotEqual(t, tokenA, tokenB)
	assert.True(t, api.VerifyToken(uidA, tokenA))
	assert.False(t, api.VerifyToken(uidA, tokenB), "another cluster's token")
	assert.False(t, api.VerifyToken(uidA, ""), "empty token")
	assert.False(t, api.VerifyToken(uidA, "garbage"))
	assert.False(t, api.VerifyToken("missing", tokenA), "unknown cluster")
	assert.Empty(t, api.ClusterToken("missing"))
}

func TestSetClusterOwner(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	creds, ok := api.Credentials(uid)
	require.True(t, ok)
	assert.Equal(t, k8sdriver.ClusterCredentials{
		Distribution: k8sdriver.DistributionUpstream, Name: uid, Minor: 31, Flavor: k8sdriver.FlavorKubernetes,
	}, creds, "a cluster no cloud created")

	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionEKS, "prod"))

	creds, _ = api.Credentials(uid)
	assert.Equal(t, k8sdriver.DistributionEKS, creds.Distribution)
	assert.Equal(t, "prod", creds.Name)

	require.True(t, api.SetClusterVersion(uid, k8sdriver.DistributionEKS, "1.33.2"))

	creds, _ = api.Credentials(uid)
	assert.Equal(t, 33, creds.Minor)

	assert.False(t, api.SetClusterOwner("missing", k8sdriver.DistributionEKS, "x"))

	_, ok = api.Credentials("missing")
	assert.False(t, ok)
}

func TestClusterTokenSurvivesSnapshot(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionGKE, "gke-1"))

	token := api.ClusterToken(uid)

	snap, err := snapshottest.Take(t.Context(), api, snapshot.Options{})
	require.NoError(t, err)

	restored := kubernetes.NewAPIServer()
	require.NoError(t, restored.Restore(t.Context(), snap))

	assert.Equal(t, token, restored.ClusterToken(uid), "a kubeconfig issued before the restart keeps working")
	assert.True(t, restored.VerifyToken(uid, token))

	creds, ok := restored.Credentials(uid)
	require.True(t, ok)
	assert.Equal(t, k8sdriver.DistributionGKE, creds.Distribution)
	assert.Equal(t, "gke-1", creds.Name)
}

// TestRestoreNeedsClusterOwner: a snapshot always says who created a cluster,
// under which name and with which token. Without them the authenticate stage
// could not tell which credentials the cluster takes, so the restore fails.
func TestRestoreNeedsClusterOwner(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	snap, err := snapshottest.Take(t.Context(), api, snapshot.Options{})
	require.NoError(t, err)
	require.NoError(t, kubernetes.NewAPIServer().Restore(t.Context(), snap))

	for _, field := range []string{"distribution", "name", "token"} {
		var state struct {
			Clusters map[string]map[string]json.RawMessage `json:"clusters"`
		}

		require.NoError(t, json.Unmarshal(snap.State, &state))
		require.Contains(t, state.Clusters[uid], field)
		delete(state.Clusters[uid], field)

		broken := snap
		broken.State, err = json.Marshal(state)
		require.NoError(t, err)

		assert.ErrorContains(t, kubernetes.NewAPIServer().Restore(t.Context(), broken), "incomplete cluster snapshot", "without %s", field)
	}
}

func TestOpenShiftOAuthTokenVerifies(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	api.SetKubeadminPassword(uid, "pw")

	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		ts.URL+"/k8s/"+uid+"/oauth/authorize?response_type=token&client_id=openshift-challenging-client", http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("kubeadmin:pw")))

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := client.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)

	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)

	frag, err := url.ParseQuery(loc.Fragment)
	require.NoError(t, err)

	token := frag.Get("access_token")
	require.NotEmpty(t, token)
	assert.True(t, api.VerifyToken(uid, token), "a token the cluster's OAuth server minted")

	other, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	assert.False(t, api.VerifyToken(other, token), "the token belongs to one cluster")
}

func TestHealthEndpoints(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	for _, p := range []string{"/healthz", "/livez", "/readyz", "/readyz/ping"} {
		resp, body := k8sGet(t, http.MethodGet, ts.URL+"/k8s/"+uid+p)
		assert.Equal(t, http.StatusOK, resp.StatusCode, p)
		assert.Equal(t, "ok", body, p)
		assert.True(t, strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain"), p)
	}

	resp, body := k8sGet(t, http.MethodHead, ts.URL+"/k8s/"+uid+"/readyz")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, body)

	resp, _ = k8sGet(t, http.MethodGet, ts.URL+"/k8s/"+uid+"/healthzz")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "only the health endpoints answer ok")
}

func TestOpenAPIRootKeepsClusterPrefix(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	resp, body := k8sGet(t, http.MethodGet, ts.URL+"/k8s/"+uid+"/openapi/v3")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var root struct {
		Paths map[string]struct {
			ServerRelativeURL string `json:"serverRelativeURL"`
		} `json:"paths"`
	}

	require.NoError(t, json.Unmarshal([]byte(body), &root))

	ref := root.Paths["api/v1"].ServerRelativeURL
	require.True(t, strings.HasPrefix(ref, "/k8s/"+uid+"/openapi/v3/api/v1"),
		"client-go requests serverRelativeURL from the host root, so it must name the cluster: %q", ref)

	resp, _ = k8sGet(t, http.MethodGet, ts.URL+ref)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// k8sGet sends one request and returns the answer and its body.
func k8sGet(t *testing.T, method, u string) (*http.Response, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, u, http.NoBody)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp, string(b)
}

func TestClusterCredentialsConcurrent(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	token := api.ClusterToken(uid)

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() { api.SetClusterOwner(uid, k8sdriver.DistributionAKS, "aks-1") })
		wg.Go(func() { _, _ = api.Credentials(uid) })
		wg.Go(func() { assert.True(t, api.VerifyToken(uid, token)) })
		wg.Go(func() {
			_, err := snapshottest.Take(t.Context(), api, snapshot.Options{})
			assert.NoError(t, err)
		})
	}

	wg.Wait()
}
