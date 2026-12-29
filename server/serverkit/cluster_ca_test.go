package serverkit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redhatopenshift/armredhatopenshift"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"google.golang.org/api/container/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	caTestName    = "same-ca"
	caTestGroup   = "same-ca-rg"
	caTestSub     = "00000000-0000-0000-0000-0000000000ca"
	caTestProject = "cloudemu-local"
)

// TestClusterCAEqualAcrossFlavours: EKS, AKS, ARO and GKE advertise the CA of
// the one PKI service, client-go connects with it, a reset replaces it and a
// restore puts it back.
func TestClusterCAEqualAcrossFlavours(t *testing.T) {
	app, eps, azure := serveManagedKubernetes(t)
	want := string(app.pki.CertPEM())

	clusters := map[string]*rest.Config{
		"eks": eksDataPlane(t, eps["aws"]),
		"aks": aksDataPlane(t, eps["azure"], azure),
		"aro": aroDataPlane(t, eps["azure"], azure),
		"gke": gkeDataPlane(t, eps["gcp"]),
	}

	for flavour, cfg := range clusters {
		if string(cfg.CAData) != want {
			t.Errorf("%s advertises another CA than the PKI service holds", flavour)
		}

		if err := serverVersion(cfg); err != nil {
			t.Errorf("%s: client-go with the advertised CA: %v", flavour, err)
		}
	}

	saved, err := bundleOf(app)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.Rebuild(); err != nil {
		t.Fatal(err)
	}

	if string(app.pki.CertPEM()) == want {
		t.Error("a reset kept the CA")
	}

	if err := serverVersion(clusters["eks"]); err == nil {
		t.Error("the listener still serves the CA from before the reset")
	}

	if _, err := app.restore(bytes.NewReader(saved)); err != nil {
		t.Fatal(err)
	}

	for flavour, cfg := range clusters {
		if err := serverVersion(cfg); err != nil {
			t.Errorf("%s after the restore: client-go with the CA from before: %v", flavour, err)
		}
	}
}

// TestRestoreKeepsClusterCAWithoutDataPlane: a snapshot from a run with the data
// plane loads into one without it, and the clusters advertise the saved CA.
func TestRestoreKeepsClusterCAWithoutDataPlane(t *testing.T) {
	on := newTestApp(t, Config{Providers: []string{"aws"}, Host: "127.0.0.1", K8sPort: "0", Ports: map[string]string{"aws": "0"}})
	want := string(on.pki.CertPEM())

	saved, err := bundleOf(on)
	if err != nil {
		t.Fatal(err)
	}

	off := newTestApp(t, Config{Providers: []string{"aws"}, Host: "127.0.0.1", Ports: map[string]string{"aws": "0"}})

	if _, err := off.restore(bytes.NewReader(saved)); err != nil {
		t.Fatal(err)
	}

	if string(off.pki.CertPEM()) != want {
		t.Error("the restore did not keep the cluster CA")
	}
}

// serveManagedKubernetes serves the clouds with managed Kubernetes and the
// Kubernetes listener on real ports. The client trusts the Azure listener.
func serveManagedKubernetes(t *testing.T) (*App, map[string]string, *http.Client) {
	t.Helper()

	dir := t.TempDir()
	certFile, endpoints := filepath.Join(dir, "azure-cert.pem"), filepath.Join(dir, "endpoints.json")

	app := newTestApp(t, Config{
		Providers: []string{"aws", "azure", "gcp"}, Host: "127.0.0.1", K8sPort: servetest.Port(t),
		Ports: map[string]string{"aws": servetest.Port(t), "azure": servetest.Port(t), "gcp": servetest.Port(t)},
		Admin: true, AzureCertFile: certFile, EndpointsFile: endpoints,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- app.Serve(ctx) }()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	eps := waitEndpointsFile(t, endpoints)

	ca, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)

	return app, eps, &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}}
}

// serverVersion calls the data plane over a new connection: client-go reuses
// the transport of an equal config, and a dialer of its own makes it unequal.
func serverVersion(cfg *rest.Config) error {
	c := rest.CopyConfig(cfg)
	c.Dial = new(net.Dialer).DialContext

	cs, err := kubernetes.NewForConfig(c)
	if err != nil {
		return err
	}

	_, err = cs.Discovery().ServerVersion()

	return err
}

func eksDataPlane(t *testing.T, endpoint string) *rest.Config {
	t.Helper()

	c := awseks.NewFromConfig(sdkconfig.AWS(endpoint, "us-east-1", "k", "s", ""))

	if _, err := c.CreateCluster(t.Context(), &awseks.CreateClusterInput{
		Name: aws.String(caTestName), RoleArn: aws.String("arn:aws:iam::123456789012:role/eks"),
		ResourcesVpcConfig: &ekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-a", "subnet-b"}},
	}); err != nil {
		t.Fatal(err)
	}

	out, err := c.DescribeCluster(t.Context(), &awseks.DescribeClusterInput{Name: aws.String(caTestName)})
	if err != nil {
		t.Fatal(err)
	}

	return sdkconfig.K8s(aws.ToString(out.Cluster.Endpoint), decodeCA(t, aws.ToString(out.Cluster.CertificateAuthority.Data)), "")
}

func aksDataPlane(t *testing.T, endpoint string, hc *http.Client) *rest.Config {
	t.Helper()
	ensureCAGroup(t, endpoint, hc)

	c, err := armcontainerservice.NewManagedClustersClient(caTestSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(endpoint, hc))
	if err != nil {
		t.Fatal(err)
	}

	p, err := c.BeginCreateOrUpdate(t.Context(), caTestGroup, caTestName, armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
		Properties: &armcontainerservice.ManagedClusterProperties{
			DNSPrefix: to.Ptr("ca"),
			AgentPoolProfiles: []*armcontainerservice.ManagedClusterAgentPoolProfile{{
				Name: to.Ptr("system"), Count: to.Ptr[int32](1), VMSize: to.Ptr("Standard_D2s_v5"),
				Mode: to.Ptr(armcontainerservice.AgentPoolModeSystem),
			}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	out, err := c.ListClusterAdminCredentials(t.Context(), caTestGroup, caTestName, nil)
	if err != nil {
		t.Fatal(err)
	}

	return kubeconfigDataPlane(t, out.Kubeconfigs[0].Value)
}

func aroDataPlane(t *testing.T, endpoint string, hc *http.Client) *rest.Config {
	t.Helper()
	ensureCAGroup(t, endpoint, hc)

	c, err := armredhatopenshift.NewOpenShiftClustersClient(
		caTestSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(endpoint, hc))
	if err != nil {
		t.Fatal(err)
	}

	p, err := c.BeginCreateOrUpdate(t.Context(), caTestGroup, caTestName, armredhatopenshift.OpenShiftCluster{
		Location: to.Ptr("eastus"),
		Properties: &armredhatopenshift.OpenShiftClusterProperties{
			ClusterProfile: &armredhatopenshift.ClusterProfile{Domain: to.Ptr("ca"), Version: to.Ptr("4.16.0")},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	out, err := c.ListAdminCredentials(t.Context(), caTestGroup, caTestName, nil)
	if err != nil {
		t.Fatal(err)
	}

	return kubeconfigDataPlane(t, decodeCA(t, *out.Kubeconfig))
}

func gkeDataPlane(t *testing.T, endpoint string) *rest.Config {
	t.Helper()

	opts := sdkconfig.GCP(endpoint+"/", nil, "")
	if err := sdkconfig.EnsureGCPProject(t.Context(), opts, caTestProject); err != nil {
		t.Fatal(err)
	}

	svc, err := container.NewService(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	parent := "projects/" + caTestProject + "/locations/us-central1"

	if _, err := svc.Projects.Locations.Clusters.Create(parent, &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: caTestName, InitialNodeCount: 1},
	}).Context(t.Context()).Do(); err != nil {
		t.Fatal(err)
	}

	cl, err := svc.Projects.Locations.Clusters.Get(parent + "/clusters/" + caTestName).Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	return sdkconfig.K8s("https://"+cl.Endpoint, decodeCA(t, cl.MasterAuth.ClusterCaCertificate), "")
}

func ensureCAGroup(t *testing.T, endpoint string, hc *http.Client) {
	t.Helper()

	if err := sdkconfig.EnsureAzureSubscription(t.Context(), endpoint, hc, sdkconfig.AdminTarget{Endpoint: endpoint}, caTestSub); err != nil {
		t.Fatal(err)
	}

	c, err := armresources.NewResourceGroupsClient(caTestSub, sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(endpoint, hc))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.CreateOrUpdate(t.Context(), caTestGroup, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatal(err)
	}
}

func kubeconfigDataPlane(t *testing.T, kubeconfig []byte) *rest.Config {
	t.Helper()

	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}

	return cfg
}

func decodeCA(t *testing.T, s string) []byte {
	t.Helper()

	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	return b
}
