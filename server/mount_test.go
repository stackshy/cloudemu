package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// cloudAdminToken is the admin token of the GCP and OCI servers under test.
const cloudAdminToken = "cloud-admin"

// cloudServers builds the in-process server of every cloud over api, with
// authentication on.
func cloudServers(api *kubernetes.APIServer) map[string]http.Handler {
	auth := config.WithEnforceAuth()

	aws := awsserver.DriversFrom(cloudemu.NewAWS(auth))
	aws.K8sAPI = api

	az := azureserver.DriversFrom(cloudemu.NewAzure(auth))
	az.K8sAPI = api

	gcp := gcpserver.DriversFrom(cloudemu.NewGCP(auth))
	gcp.K8sAPI, gcp.AdminToken = api, cloudAdminToken

	oci := ociserver.DriversFrom(cloudemu.NewOCI(auth))
	oci.K8sAPI, oci.AdminToken = api, cloudAdminToken

	return map[string]http.Handler{
		"aws": awsserver.New(aws), "azure": azureserver.New(az), "gcp": gcpserver.New(gcp), "oci": ociserver.New(oci),
	}
}

// TestClusterTokenOnEveryCloudServer calls a cluster through the in-process
// server of each cloud with client-go: the cluster takes its own token and no
// other, as on the Kubernetes listener of serve.
func TestClusterTokenOnEveryCloudServer(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	otherUID, _ := api.RegisterCluster()

	for name, h := range cloudServers(api) {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(h)
			t.Cleanup(ts.Close)

			list := func(token string) error {
				cs, err := k8sclient.NewForConfig(&rest.Config{Host: ts.URL + "/k8s/" + uid, BearerToken: token})
				require.NoError(t, err)

				_, err = cs.CoreV1().Namespaces().List(t.Context(), metav1.ListOptions{})

				return err
			}

			require.NoError(t, list(api.ClusterToken(uid)), "the cluster's token")

			err := list(api.ClusterToken(otherUID))
			assert.True(t, apierrors.IsUnauthorized(err), "another cluster's token: %v", err)

			err = list("ya29.some-cloud-token")
			assert.True(t, apierrors.IsUnauthorized(err), "a token no cluster issued: %v", err)

			err = list("")
			assert.True(t, apierrors.IsForbidden(err), "no token: %v", err)
		})
	}
}

// TestSigV4DoesNotReachACluster signs a request with an IAM key of the
// account. An API server reads no SigV4 header, so an EKS cluster refuses it
// like a request without credentials.
func TestSigV4DoesNotReachACluster(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionEKS, "prod"))
	require.True(t, api.SetClusterVersion(uid, k8sdriver.DistributionEKS, "1.33"))

	cloud := cloudemu.NewAWS(config.WithEnforceAuth())
	d := awsserver.DriversFrom(cloud)
	d.K8sAPI = api

	_, err := cloud.IAM.CreateUser(t.Context(), iamdriver.UserConfig{Name: "ops"})
	require.NoError(t, err)

	key, err := cloud.IAM.CreateAccessKey(t.Context(), iamdriver.AccessKeyConfig{UserName: "ops"})
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/k8s/"+uid+"/api/v1/namespaces", http.NoBody)

	const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

	require.NoError(t, v4.NewSigner().SignHTTP(t.Context(),
		awssdk.Credentials{AccessKeyID: key.AccessKeyID, SecretAccessKey: key.SecretAccessKey},
		req, emptyHash, "eks", "us-east-1", time.Now()))

	rec := httptest.NewRecorder()
	awsserver.New(d).ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), `"kind":"Status"`)
}

// TestOneVerifierInstance gives the servers of all clouds the Kubernetes server
// a listener serves, as serve does: one verifier answers for the cluster on
// every port.
func TestOneVerifierInstance(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()
	require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionEKS, "prod"))

	asked := 0
	verifiers := &kubeserver.Verifiers{}
	verifiers.Register(k8sdriver.DistributionEKS, func(_ *http.Request, c k8sdriver.ClusterCredentials, token string) bool {
		asked++

		return c.Name == "prod" && token == "eks-token"
	})

	shared := kubeserver.NewServer(api, kubeserver.Access{EnforceAuth: true, Verifiers: verifiers})
	fronts := sharedMounts(shared)
	fronts["listener"] = shared

	for name, h := range fronts {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/k8s/"+uid+"/api/v1/namespaces", http.NoBody)
		req.Header.Set("Authorization", "Bearer eks-token")

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", name, rec.Body)
	}

	assert.Equal(t, len(fronts), asked, "each request asks the shared verifier once")
}

// sharedMounts builds the server of every cloud with shared at /k8s/.
func sharedMounts(shared *server.Server) map[string]http.Handler {
	aws := awsserver.DriversFrom(cloudemu.NewAWS())
	aws.K8sServer = shared

	az := azureserver.DriversFrom(cloudemu.NewAzure())
	az.K8sServer = shared

	gcp := gcpserver.DriversFrom(cloudemu.NewGCP())
	gcp.K8sServer = shared

	oci := ociserver.DriversFrom(cloudemu.NewOCI())
	oci.K8sServer = shared

	return map[string]http.Handler{
		"aws": awsserver.New(aws), "azure": azureserver.New(az), "gcp": gcpserver.New(gcp), "oci": ociserver.New(oci),
	}
}

// TestAliasedPathReachesNoCluster: the GCP server strips the API name of
// /{api}.googleapis.com/... before it routes. A cluster path behind such a name
// must not reach the cluster with Google credentials.
func TestAliasedPathReachesNoCluster(t *testing.T) {
	api := kubernetes.NewAPIServer()
	uid, _ := api.RegisterCluster()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"/container.googleapis.com/k8s/"+uid+"/api/v1/namespaces", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+cloudAdminToken)

	rec := httptest.NewRecorder()
	cloudServers(api)["gcp"].ServeHTTP(rec, req)

	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
}
