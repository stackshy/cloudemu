package sdkconfig_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/compute"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/iterator"
	gtransport "google.golang.org/api/transport/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"k8s.io/client-go/kubernetes"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	kustodriver "github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

const (
	testSub     = "11111111-1111-1111-1111-111111111111"
	clusterHost = "testcluster.eastus.kusto.windows.net"
	testToken   = "test-token"
	testTimeout = 30 * time.Second
)

func testContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)

	return ctx
}

// TestBuildersReachInProcessServer makes one real SDK call per builder against
// an in-process server, so every builder is proven to reach the emulator.
func TestBuildersReachInProcessServer(t *testing.T) {
	t.Run("aws/s3", testAWSS3)
	t.Run("azure/resource-groups", testAzureResourceGroups)
	t.Run("gcp/gcs", testGCS)
	t.Run("gcp/bearer-token", testGCPBearerToken)
	t.Run("gcp/grpc", testGCPGRPC)
	t.Run("oci/vcn", testOCIVcns)
	t.Run("k8s/version", testK8sVersion)
	t.Run("azure/databricks-host", testDatabricksHost)
	t.Run("azure/kusto-host", testKustoHost)
	t.Run("azure/bad-ca", testBadCA)
}

func testAWSS3(t *testing.T) {
	ctx := testContext(t)

	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	client := awss3.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""), func(o *awss3.Options) {
		o.UsePathStyle = true
	})

	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: to.Ptr("sdkconfig-bucket")}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	out, err := client.ListBuckets(ctx, &awss3.ListBucketsInput{})
	if err != nil {
		t.Fatalf("ListBuckets: %v", err)
	}

	if len(out.Buckets) != 1 || *out.Buckets[0].Name != "sdkconfig-bucket" {
		t.Fatalf("ListBuckets = %+v, want sdkconfig-bucket", out.Buckets)
	}
}

func testAzureResourceGroups(t *testing.T) {
	ctx := testContext(t)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSub))))
	t.Cleanup(ts.Close)

	client, err := armresources.NewResourceGroupsClient(testSub, sdkconfig.AzureCredential(),
		sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatalf("NewResourceGroupsClient: %v", err)
	}

	if _, err := client.CreateOrUpdate(ctx, "rg-sdkconfig", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}

	var names []string

	pager := client.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("list resource groups: %v", err)
		}

		for _, rg := range page.Value {
			names = append(names, *rg.Name)
		}
	}

	if len(names) != 1 || names[0] != "rg-sdkconfig" {
		t.Fatalf("resource groups = %v, want [rg-sdkconfig]", names)
	}
}

func testGCS(t *testing.T) {
	ctx := testContext(t)

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("sdkconfig-project"))))
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(ctx, sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Bucket("sdkconfig-bucket").Create(ctx, "sdkconfig-project", nil); err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	var names []string

	it := client.Buckets(ctx, "sdkconfig-project")

	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("list buckets: %v", err)
		}

		names = append(names, attrs.Name)
	}

	if len(names) != 1 || names[0] != "sdkconfig-bucket" {
		t.Fatalf("buckets = %v, want [sdkconfig-bucket]", names)
	}
}

func testGCPBearerToken(t *testing.T) {
	ctx := testContext(t)

	var (
		mu   sync.Mutex
		auth []string
	)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"projects/1","projectId":"p1","state":"ACTIVE"}`)
	}))
	t.Cleanup(ts.Close)

	for _, hc := range []*http.Client{nil, ts.Client()} {
		svc, err := crm.NewService(ctx, sdkconfig.GCP(ts.URL, hc, testToken)...)
		if err != nil {
			t.Fatalf("crm.NewService: %v", err)
		}

		if _, err := svc.Projects.Get("projects/p1").Context(ctx).Do(); err != nil {
			t.Fatalf("get project: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()

	if len(auth) != 2 || auth[0] != "Bearer "+testToken || auth[1] != "Bearer "+testToken {
		t.Fatalf("Authorization headers = %q, want two %q", auth, "Bearer "+testToken)
	}
}

func testGCPGRPC(t *testing.T) {
	ctx := testContext(t)

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	gotAuth := make(chan string, 1)
	srv := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo,
		next grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		select {
		case gotAuth <- strings.Join(md.Get("authorization"), ","):
		default:
		}

		return next(ctx, req)
	}))
	healthpb.RegisterHealthServer(srv, health.NewServer())

	go func() { _ = srv.Serve(ln) }()

	t.Cleanup(srv.Stop)

	conn, err := gtransport.Dial(ctx, sdkconfig.GCPGRPC(ln.Addr().String(), testToken)...)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}

	if resp.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health = %v, want SERVING", resp.GetStatus())
	}

	if got := <-gotAuth; got != "Bearer "+testToken {
		t.Fatalf("authorization metadata = %q, want %q", got, "Bearer "+testToken)
	}
}

func testOCIVcns(t *testing.T) {
	ctx := testContext(t)

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(cloudemu.NewOCI())))
	t.Cleanup(ts.Close)

	cp, err := sdkconfig.OCI()
	if err != nil {
		t.Fatalf("OCI: %v", err)
	}

	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(cp)
	if err != nil {
		t.Fatalf("NewVirtualNetworkClient: %v", err)
	}

	client.Host = ts.URL

	if _, err := client.CreateVcn(ctx, core.CreateVcnRequest{CreateVcnDetails: core.CreateVcnDetails{
		CompartmentId: common.String(config.DefaultTenancyOCID),
		CidrBlock:     common.String("10.0.0.0/16"),
		DisplayName:   common.String("sdkconfig-vcn"),
	}}); err != nil {
		t.Fatalf("CreateVcn: %v", err)
	}

	out, err := client.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(config.DefaultTenancyOCID)})
	if err != nil {
		t.Fatalf("ListVcns: %v", err)
	}

	if len(out.Items) != 1 || *out.Items[0].DisplayName != "sdkconfig-vcn" {
		t.Fatalf("ListVcns = %+v, want sdkconfig-vcn", out.Items)
	}
}

func testK8sVersion(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" || r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, "unexpected request", http.StatusUnauthorized)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"32","gitVersion":"v1.32.0"}`)
	}))
	t.Cleanup(ts.Close)

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})

	cs, err := kubernetes.NewForConfig(sdkconfig.K8s(ts.URL, caPEM, testToken))
	if err != nil {
		t.Fatalf("kubernetes.NewForConfig: %v", err)
	}

	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		t.Fatalf("ServerVersion: %v", err)
	}

	if v.GitVersion != "v1.32.0" {
		t.Fatalf("GitVersion = %q, want v1.32.0", v.GitVersion)
	}
}

// hostRecorder serves the Azure server over TLS with a certificate for the
// workspace and cluster hosts, and records the Host header and TLS server
// name of every request.
type hostRecorder struct {
	workspaceHost string // of the one Databricks workspace

	mu    sync.Mutex
	hosts map[string]string // Host header -> TLS server name
}

func (h *hostRecorder) seen(host string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	sni, ok := h.hosts[host]

	return sni, ok
}

func newAzureHostServer(t *testing.T) (*httptest.Server, []byte, *hostRecorder) {
	t.Helper()

	ctx := testContext(t)
	cloud := cloudemu.NewAzure()

	ws, err := cloud.Databricks.CreateWorkspace(ctx, dbxdriver.WorkspaceConfig{
		Name: "ws", ResourceGroup: "rg", Location: "eastus", ManagedResourceGroupID: "/subscriptions/s/resourceGroups/m",
	})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cluster := kustodriver.ClusterRef{Subscription: "s", ResourceGroup: "rg", Name: "testcluster"}
	if _, _, err := cloud.Kusto.CreateOrUpdateCluster(ctx, cluster, kustodriver.ClusterInput{Location: "eastus"}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if _, _, err := cloud.Kusto.CreateOrUpdateDatabase(ctx, cluster, "telemetry", kustodriver.DatabaseInput{}); err != nil {
		t.Fatalf("create database: %v", err)
	}

	rec := &hostRecorder{workspaceHost: ws.WorkspaceURL, hosts: map[string]string{}}
	azure := azureserver.NewFromProvider(cloud)

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.hosts[r.Host] = r.TLS.ServerName
		rec.mu.Unlock()

		azure.ServeHTTP(w, r)
	}))

	cert, caPEM := selfSignedCert(t, "127.0.0.1", ws.WorkspaceURL, "*.eastus.kusto.windows.net")
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	ts.StartTLS()
	t.Cleanup(ts.Close)

	return ts, caPEM, rec
}

func testDatabricksHost(t *testing.T) {
	ctx := testContext(t)
	ts, caPEM, rec := newAzureHostServer(t)

	w, err := databricks.NewWorkspaceClient(sdkconfig.Databricks(ts.Listener.Addr().String(), rec.workspaceHost, testToken, caPEM))
	if err != nil {
		t.Fatalf("NewWorkspaceClient: %v", err)
	}

	if _, err := w.Clusters.ListAll(ctx, compute.ListClustersRequest{}); err != nil {
		t.Fatalf("list clusters: %v", err)
	}

	if sni, ok := rec.seen(rec.workspaceHost); !ok || sni != rec.workspaceHost {
		t.Fatalf("request for %s: seen=%v server name=%q", rec.workspaceHost, ok, sni)
	}
}

func testKustoHost(t *testing.T) {
	ctx := testContext(t)
	ts, caPEM, rec := newAzureHostServer(t)

	client := sdkconfig.Kusto("https://"+ts.Listener.Addr().String(), clusterHost, caPEM)

	body := strings.NewReader(`{"db":"telemetry","csl":".create table Metrics (host:string)"}`)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+clusterHost+"/v1/rest/mgmt", body)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("kusto mgmt: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("kusto mgmt status %d: %s", resp.StatusCode, b)
	}

	if sni, ok := rec.seen(clusterHost); !ok || sni != clusterHost {
		t.Fatalf("request for %s: seen=%v server name=%q", clusterHost, ok, sni)
	}

	other, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	if resp, err := client.Do(other); !errors.Is(err, sdkconfig.ErrUnexpectedHost) {
		if resp != nil {
			resp.Body.Close()
		}

		t.Fatalf("request to another host: err = %v, want ErrUnexpectedHost", err)
	}
}

func testBadCA(t *testing.T) {
	ctx := testContext(t)
	client := sdkconfig.Kusto("127.0.0.1:1", clusterHost, []byte("not a certificate"))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+clusterHost+"/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	if resp, err := client.Do(req); !errors.Is(err, sdkconfig.ErrNoCertificate) {
		if resp != nil {
			resp.Body.Close()
		}

		t.Fatalf("err = %v, want ErrNoCertificate", err)
	}
}

// selfSignedCert returns a self-signed certificate for the given hosts (IP
// addresses or DNS names) and its PEM, which clients use as the trusted root.
func selfSignedCert(t *testing.T, hosts ...string) (tls.Certificate, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "sdkconfig test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestEnsureGCPProjectIdempotent(t *testing.T) {
	ctx := testContext(t)

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP()))
	t.Cleanup(ts.Close)

	opts := sdkconfig.GCP(ts.URL, ts.Client(), "")

	for i := range 2 {
		if err := sdkconfig.EnsureGCPProject(ctx, opts, "sdkconfig-proj"); err != nil {
			t.Fatalf("EnsureGCPProject call %d: %v", i+1, err)
		}
	}

	svc, err := crm.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.Delete("projects/sdkconfig-proj").Context(ctx).Do(); err != nil {
		t.Fatalf("delete project: %v", err)
	}

	err = sdkconfig.EnsureGCPProject(ctx, opts, "sdkconfig-proj")
	if !errors.Is(err, sdkconfig.ErrProjectNotActive) || !strings.Contains(err.Error(), "DELETE_REQUESTED") {
		t.Fatalf("after delete: err = %v, want ErrProjectNotActive naming DELETE_REQUESTED", err)
	}
}

// fakeCRM is a Cloud Resource Manager whose create operation finishes on the
// second poll, so the polling path runs.
type fakeCRM struct {
	mu      sync.Mutex
	created bool
	polls   int
	opError bool
}

func (f *fakeCRM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v3/projects/p1":
		if !f.created {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":404,"message":"not found","status":"NOT_FOUND"}}`)

			return
		}

		_, _ = io.WriteString(w, `{"name":"projects/1","projectId":"p1","state":"ACTIVE"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/v3/projects":
		_, _ = io.WriteString(w, `{"name":"operations/op1","done":false}`)
	case r.Method == http.MethodGet && r.URL.Path == "/v3/operations/op1":
		f.polls++
		if f.polls < 2 {
			_, _ = io.WriteString(w, `{"name":"operations/op1","done":false}`)
			return
		}

		if f.opError {
			_, _ = io.WriteString(w, `{"name":"operations/op1","done":true,"error":{"code":9,"message":"quota"}}`)
			return
		}

		f.created = true
		_, _ = io.WriteString(w, `{"name":"operations/op1","done":true,"response":{}}`)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
	}
}

func TestEnsureGCPProjectPollsOperation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		opError bool
		wantErr error
	}{
		{name: "done", opError: false, wantErr: nil},
		{name: "failed", opError: true, wantErr: sdkconfig.ErrOperationFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeCRM{opError: tc.opError}

			ts := httptest.NewServer(f)
			t.Cleanup(ts.Close)

			err := sdkconfig.EnsureGCPProject(testContext(t), sdkconfig.GCP(ts.URL, ts.Client(), ""), "p1")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}

			f.mu.Lock()
			defer f.mu.Unlock()

			if f.polls != 2 {
				t.Fatalf("polls = %d, want 2", f.polls)
			}
		})
	}
}

func TestEnsureAzureSubscriptionExisting(t *testing.T) {
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(testSub))))
	t.Cleanup(ts.Close)

	err := sdkconfig.EnsureAzureSubscription(testContext(t), ts.URL, ts.Client(), sdkconfig.AdminTarget{}, "nope")
	if !errors.Is(err, sdkconfig.ErrSubscriptionMissing) {
		t.Fatalf("unknown subscription: err = %v, want ErrSubscriptionMissing", err)
	}

	if err := sdkconfig.EnsureAzureSubscription(testContext(t), ts.URL, ts.Client(), sdkconfig.AdminTarget{}, testSub); err != nil {
		t.Fatalf("EnsureAzureSubscription: %v", err)
	}
}

// fakeARM answers 404 SubscriptionNotFound until the fake admin seeds the
// subscription, then 200.
type fakeARM struct {
	mu     sync.Mutex
	seeded map[string]bool
	seeds  []string // raw seed bodies
	auth   []string // Authorization of each seed request
}

func (f *fakeARM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Method == http.MethodPost && r.URL.Path == "/_cloudemu/seed" {
		b, _ := io.ReadAll(r.Body)
		f.seeds = append(f.seeds, string(b))
		f.auth = append(f.auth, r.Header.Get("Authorization"))

		var body struct {
			AzureSubscriptions []string `json:"azureSubscriptions"`
		}

		if err := json.Unmarshal(b, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		for _, id := range body.AzureSubscriptions {
			f.seeded[id] = true
		}

		w.WriteHeader(http.StatusOK)

		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/subscriptions/")
	if r.URL.Query().Get("api-version") != "2022-12-01" || !f.seeded[id] {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"SubscriptionNotFound","message":"The subscription '`+id+`' could not be found."}}`)

		return
	}

	_, _ = io.WriteString(w, `{"subscriptionId":"`+id+`","state":"Enabled"}`)
}

func TestEnsureAzureSubscriptionSeedsOn404(t *testing.T) {
	f := &fakeARM{seeded: map[string]bool{}}

	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)

	err := sdkconfig.EnsureAzureSubscription(testContext(t), ts.URL, ts.Client(), sdkconfig.AdminTarget{}, testSub)
	if !errors.Is(err, sdkconfig.ErrSubscriptionMissing) || !strings.Contains(err.Error(), testSub) {
		t.Fatalf("zero AdminTarget: err = %v, want ErrSubscriptionMissing naming %s", err, testSub)
	}

	admin := sdkconfig.AdminTarget{Endpoint: ts.URL, Token: "admin-token"}
	if err := sdkconfig.EnsureAzureSubscription(testContext(t), ts.URL, ts.Client(), admin, testSub); err != nil {
		t.Fatalf("EnsureAzureSubscription: %v", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	want := `{"azureSubscriptions":["` + testSub + `"]}`
	if len(f.seeds) != 1 || f.seeds[0] != want {
		t.Fatalf("seed bodies = %q, want one %q", f.seeds, want)
	}

	if f.auth[0] != "Bearer admin-token" {
		t.Fatalf("seed Authorization = %q, want Bearer admin-token", f.auth[0])
	}
}

// TestWithAPIVersion: a raw Azure request gets the api-version the test names,
// and a URL that carries one stays as it is.
func TestWithAPIVersion(t *testing.T) {
	const v = "2021-04-01"

	for in, want := range map[string]string{
		"/subscriptions/s":                            "/subscriptions/s?api-version=" + v,
		"https://127.0.0.1:1/providers?$expand=x":     "https://127.0.0.1:1/providers?$expand=x&api-version=" + v,
		"/subscriptions/s?api-version=1999-01-01":     "/subscriptions/s?api-version=1999-01-01",
		"/subscriptions/s?$top=1&api-version=7.4":     "/subscriptions/s?$top=1&api-version=7.4",
		"/subscriptions/s?old-api-version=1999-01-01": "/subscriptions/s?old-api-version=1999-01-01&api-version=" + v,
	} {
		if got := sdkconfig.WithAPIVersion(in, v); got != want {
			t.Errorf("WithAPIVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
