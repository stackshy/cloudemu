package kubernetes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

const adminToken = "admin-token"

// gated starts the data plane under authentication and returns its URL.
func gated(t *testing.T, api *k8s.APIServer, verifiers *kubeserver.Verifiers) string {
	t.Helper()

	ts := httptest.NewServer(kubeserver.NewServer(api,
		kubeserver.Access{EnforceAuth: true, AdminToken: adminToken, Verifiers: verifiers}))
	t.Cleanup(ts.Close)

	return ts.URL
}

// clientset is client-go aimed at cluster uid with bearer token ("" sends none).
func clientset(t *testing.T, base, uid, token string) *kubernetes.Clientset {
	t.Helper()

	cs, err := kubernetes.NewForConfig(&rest.Config{Host: base + "/k8s/" + uid, BearerToken: token})
	require.NoError(t, err)

	return cs
}

func listNamespaces(ctx context.Context, cs *kubernetes.Clientset) error {
	_, err := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})

	return err
}

func TestAnonymousStatusPerFlavor(t *testing.T) {
	api := k8s.NewAPIServer()
	base := gated(t, api, &kubeserver.Verifiers{})

	for _, c := range []struct {
		dist        k8sdriver.Distribution
		version     string
		forbidden   bool // 403 rather than 401
		versionOpen bool
	}{
		{k8sdriver.DistributionEKS, "1.33.1", false, false},
		{k8sdriver.DistributionEKS, "1.32.0", false, false},
		{k8sdriver.DistributionEKS, "1.31.9", true, true}, // anonymous access was limited in 1.32
		{k8sdriver.DistributionAKS, "1.33.1", true, true},
		{k8sdriver.DistributionGKE, "1.33.1", true, true},
		{k8sdriver.DistributionUpstream, "1.33.1", true, true},
	} {
		uid, _ := api.RegisterCluster()
		require.True(t, api.SetClusterOwner(uid, c.dist, "c-"+string(c.dist)))
		require.True(t, api.SetClusterVersion(uid, c.dist, c.version))

		anon := clientset(t, base, uid, "")
		err := listNamespaces(t.Context(), anon)

		if c.forbidden {
			assert.True(t, apierrors.IsForbidden(err), "%s anonymous list: %v", c.dist, err)
		} else {
			assert.True(t, apierrors.IsUnauthorized(err), "%s anonymous list: %v", c.dist, err)
		}

		_, err = anon.Discovery().ServerVersion()
		assert.Equal(t, c.versionOpen, err == nil, "%s anonymous /version: %v", c.dist, err)

		body, err := anon.Discovery().RESTClient().Get().AbsPath("/readyz").DoRaw(t.Context())
		require.NoError(t, err, "%s anonymous /readyz", c.dist)
		assert.Equal(t, "ok", string(body))
	}
}

func TestClusterTokenAuthenticates(t *testing.T) {
	api := k8s.NewAPIServer()
	base := gated(t, api, &kubeserver.Verifiers{})
	ctx := t.Context()

	uidA, _ := api.RegisterCluster()
	uidB, _ := api.RegisterCluster()

	require.NoError(t, listNamespaces(ctx, clientset(t, base, uidA, api.ClusterToken(uidA))), "the cluster's own token")
	require.NoError(t, listNamespaces(ctx, clientset(t, base, uidA, adminToken)), "the admin token")

	err := listNamespaces(ctx, clientset(t, base, uidA, api.ClusterToken(uidB)))
	assert.True(t, apierrors.IsUnauthorized(err), "another cluster's token: %v", err)

	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "garbage"}}
	_, err = clientset(t, base, uidA, "garbage").CoreV1().ConfigMaps("default").Create(ctx, cm, metav1.CreateOptions{})
	assert.True(t, apierrors.IsUnauthorized(err), "a garbage token: %v", err)

	_, err = clientset(t, base, uidA, api.ClusterToken(uidA)).CoreV1().ConfigMaps("default").Get(ctx, "garbage", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "nothing was created: %v", err)
}

func TestVerifierPerDistribution(t *testing.T) {
	api := k8s.NewAPIServer()
	verifiers := &kubeserver.Verifiers{}
	verifiers.Register(k8sdriver.DistributionGKE, func(_ *http.Request, c k8sdriver.ClusterCredentials, token string) bool {
		return token == "google-token" && c.Name == "gke-1"
	})

	base := gated(t, api, verifiers)

	gke, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(gke, k8sdriver.DistributionGKE, "gke-1"))

	eks, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(eks, k8sdriver.DistributionEKS, "eks-1"))

	require.NoError(t, listNamespaces(t.Context(), clientset(t, base, gke, "google-token")), "the GKE adapter's token")

	err := listNamespaces(t.Context(), clientset(t, base, eks, "google-token"))
	assert.True(t, apierrors.IsUnauthorized(err), "a GKE token on an EKS cluster: %v", err)

	for _, uid := range []string{gke, eks} {
		err := listNamespaces(t.Context(), clientset(t, base, uid, api.ClusterToken(uid)))
		assert.True(t, apierrors.IsUnauthorized(err), "EKS and GKE clusters have no static token: %v", err)
	}
}

func TestOpenShiftOAuthIsPublic(t *testing.T) {
	api := k8s.NewAPIServer()
	base := gated(t, api, &kubeserver.Verifiers{})

	ocp, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	plain, _ := api.RegisterCluster()

	assert.Equal(t, http.StatusOK, status(t, base+"/k8s/"+ocp+"/.well-known/oauth-authorization-server", ""))
	assert.Equal(t, http.StatusForbidden, status(t, base+"/k8s/"+plain+"/.well-known/oauth-authorization-server", ""),
		"only an OpenShift cluster runs an OAuth server")
}

func TestPathsOutsideAClusterNeedTheAdminToken(t *testing.T) {
	api := k8s.NewAPIServer()
	base := gated(t, api, &kubeserver.Verifiers{})

	assert.Equal(t, http.StatusUnauthorized, status(t, base+"/openapi/v3", ""))
	assert.Equal(t, http.StatusOK, status(t, base+"/openapi/v3", adminToken))
	assert.Equal(t, http.StatusUnauthorized, status(t, base+"/k8s/missing/api", ""), "an unknown cluster, anonymous")
	assert.Equal(t, http.StatusNotFound, status(t, base+"/k8s/missing/api", "other"), "an unknown cluster, with a token")
}

// status sends a GET with bearer token ("" sends none) and returns the status.
func status(t *testing.T, u, token string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, http.NoBody)
	require.NoError(t, err)

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	return resp.StatusCode
}

// TestGateConcurrent verifies tokens from many goroutines while clusters are
// registered and their owners set, as kubectl traffic does during create.
func TestGateConcurrent(t *testing.T) {
	api := k8s.NewAPIServer()
	verifiers := &kubeserver.Verifiers{}
	verifiers.Register(k8sdriver.DistributionGKE, func(_ *http.Request, _ k8sdriver.ClusterCredentials, token string) bool { return token == "google" })
	base := gated(t, api, verifiers)

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			uid, _ := api.RegisterCluster()
			api.SetClusterOwner(uid, k8sdriver.DistributionGKE, "gke-"+uid)
			assert.Equal(t, http.StatusOK, status(t, base+"/k8s/"+uid+"/api/v1/namespaces", "google"))
			assert.Equal(t, http.StatusUnauthorized, status(t, base+"/k8s/"+uid+"/api/v1/namespaces", "other"))
		})
	}

	wg.Wait()
}

// TestAnonymousForbiddenNamesTheResource: the 403 an anonymous request gets is
// the one a real apiserver's authorizer writes, naming the verb, the resource,
// its API group and namespace, or the path of a non-resource request.
func TestAnonymousForbiddenNamesTheResource(t *testing.T) {
	api := k8s.NewAPIServer()
	base := gated(t, api, &kubeserver.Verifiers{})
	uid, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionAKS, "aks"))

	err := listNamespaces(t.Context(), clientset(t, base, uid, ""))
	assert.EqualError(t, err,
		`namespaces is forbidden: User "system:anonymous" cannot list resource "namespaces" in API group "" at the cluster scope`)

	cases := []struct {
		method, path string
		message      string
		details      *metav1.StatusDetails
	}{
		{http.MethodGet, "/api/v1/namespaces/default/pods/web",
			`pods "web" is forbidden: User "system:anonymous" cannot get resource "pods" in API group "" in the namespace "default"`,
			&metav1.StatusDetails{Name: "web", Kind: "pods"}},
		{http.MethodGet, "/api/v1/namespaces/default/pods?watch=true",
			`pods is forbidden: User "system:anonymous" cannot watch resource "pods" in API group "" in the namespace "default"`,
			&metav1.StatusDetails{Kind: "pods"}},
		{http.MethodPost, "/apis/apps/v1/namespaces/default/deployments",
			`deployments.apps is forbidden: User "system:anonymous" cannot create resource "deployments" in API group "apps" ` +
				`in the namespace "default"`,
			&metav1.StatusDetails{Group: "apps", Kind: "deployments"}},
		{http.MethodDelete, "/api/v1/namespaces/default/configmaps",
			`configmaps is forbidden: User "system:anonymous" cannot deletecollection resource "configmaps" in API group "" ` +
				`in the namespace "default"`,
			&metav1.StatusDetails{Kind: "configmaps"}},
		{http.MethodGet, "/api/v1/namespaces/kube-system",
			`namespaces "kube-system" is forbidden: User "system:anonymous" cannot get resource "namespaces" in API group "" ` +
				`in the namespace "kube-system"`,
			&metav1.StatusDetails{Name: "kube-system", Kind: "namespaces"}},
		{http.MethodGet, "/api/v1/namespaces/default/pods/web/log",
			`pods "web" is forbidden: User "system:anonymous" cannot get resource "pods/log" in API group "" in the namespace "default"`,
			&metav1.StatusDetails{Name: "web", Kind: "pods"}},
		{http.MethodGet, "/api", `forbidden: User "system:anonymous" cannot get path "/api"`, &metav1.StatusDetails{}},
		{http.MethodPost, "/apis/apps/v1", `forbidden: User "system:anonymous" cannot post path "/apis/apps/v1"`, &metav1.StatusDetails{}},
	}

	for _, c := range cases {
		req, err := http.NewRequestWithContext(t.Context(), c.method, base+"/k8s/"+uid+c.path, http.NoBody)
		require.NoError(t, err)

		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)

		var st metav1.Status
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&st))
		_ = resp.Body.Close()

		assert.Equal(t, http.StatusForbidden, resp.StatusCode, c.path)
		assert.Equal(t, "Status", st.Kind, c.path)
		assert.Equal(t, metav1.StatusReasonForbidden, st.Reason, c.path)
		assert.Equal(t, int32(http.StatusForbidden), st.Code, c.path)
		assert.Equal(t, c.message, st.Message, "%s %s", c.method, c.path)
		assert.Equal(t, c.details, st.Details, "%s %s", c.method, c.path)
	}
}
