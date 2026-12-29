package terraform_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/stretchr/testify/require"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// step is one stage of a fixture's lifecycle. Steps run in the order of
// allSteps, each as a subtest, and stop at the first failure.
type step string

const (
	stepInit            step = "init"              // tofu init
	stepApply           step = "apply"             // apply with tag_value v1
	stepPlan            step = "plan"              // no changes
	stepUpdate          step = "update"            // apply tag_value v2: an in-place update
	stepPlanAfterUpdate step = "plan-after-update" // no changes
	stepImport          step = "import"            // state rm + import of every resource, then no changes
	stepSnapshotRestore step = "snapshot-restore"  // serve only: admin snapshot, reset, restore, then no changes
	stepPersistRestart  step = "persist-restart"   // serve only: --persist graceful restart, then no changes
	stepDestroy         step = "destroy"           // destroy
	stepImportMissing   step = "import-missing"    // importing each destroyed object into an empty workdir fails
)

func allSteps() []step {
	return []step{stepInit, stepApply, stepPlan, stepUpdate, stepPlanAfterUpdate, stepImport,
		stepSnapshotRestore, stepPersistRestart, stepDestroy, stepImportMissing}
}

// serveOnly reports the steps that need a serve process.
func serveOnly(s step) bool { return s == stepSnapshotRestore || s == stepPersistRestart }

// backend is where a row's Terraform points.
type backend string

const (
	backendInProcess backend = "inprocess" // httptest server around the AWS wire handler
	backendServe     backend = "serve"     // cloudemu serve through servetest (binary, or CLOUDEMU_IMAGE)
)

func allBackends() []backend { return []backend{backendInProcess, backendServe} }

// Terraform legs: one CI job per cloud (Contrib (terraform)), on every PR.
const (
	legAWS   = "aws"
	legAzure = "azure"
	legGCP   = "gcp"
	legK8s   = "k8s"
	legOCI   = "oci"
)

// lifecycleRow is one row of TestTerraformLifecycle. Name is the fixture
// directory, or <fixture>-<flag> for a serve-flag row over an existing
// fixture (then Fixture names the directory). A row runs every step its
// backend can run unless Steps limits it; Gaps marks steps that fail today.
// EnforceAuth starts serve with --enforce-auth and has an aws row sign with a
// key seeded before init.
type lifecycleRow struct {
	Name        string
	Fixture     string
	Flags       []string
	EnforceAuth bool
	Leg         string
	Backends    []backend
	Steps       []step
	Gaps        map[step]*servetest.Gap
	Services    []string // the snapshot keys the fixture writes; stepSnapshotRestore checks them
}

func (r lifecycleRow) fixture() string {
	if r.Fixture != "" {
		return r.Fixture
	}

	return r.Name
}

// steps returns the steps the row runs on b, in order.
func (r lifecycleRow) steps(b backend) []step {
	var out []step

	for _, s := range allSteps() {
		if (r.Steps == nil || slices.Contains(r.Steps, s)) && (b == backendServe || !serveOnly(s)) {
			out = append(out, s)
		}
	}

	return out
}

func lifecycleRows() []lifecycleRow {
	both := []backend{backendInProcess, backendServe}
	serve := []backend{backendServe}

	return []lifecycleRow{
		{Name: "aws-compute-messaging", Leg: legAWS, Backends: both, Services: []string{
			"aws@<region>/cloudwatch", "aws@<region>/ec2", "aws@<region>/ecs", "aws@<region>/eventbridge",
			"aws@<region>/kinesis", "aws@<region>/lambda", "aws@<region>/sfn", "aws@<region>/sns", "aws@<region>/sqs",
			"aws@<region>/vpc",
		}},
		{Name: "aws-kms-external", Leg: legAWS, Backends: both, Steps: externalKeySteps(), Services: []string{"aws@<region>/kms"}},
		{Name: "aws-lambda-layer", Leg: legAWS, Backends: both, Steps: stepsWithoutImport(), Services: []string{
			"aws@<region>/lambda", "bodies",
		}},
		{Name: "aws-resourceexplorer", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/resourceexplorer"}},
		{Name: "aws-security-management", Leg: legAWS, Backends: both, Services: []string{
			"aws/iam", "aws@<region>/cloudtrail", "aws@<region>/cloudwatch", "aws@<region>/cognito", "aws@<region>/glue",
			"aws@<region>/kms", "aws@<region>/redshift", "aws@<region>/s3", "aws@<region>/secretsmanager", "aws@<region>/ssm",
		}},
		{Name: "aws-servicequotas", Leg: legAWS, Backends: both, Steps: quotaSteps(), Services: []string{"aws@<region>/servicequotas"}},
		{Name: "azure-aro", Leg: legAzure, Backends: serve, Services: []string{"azure/aro", "azure/vnet"}},
		{Name: "azure-conflicts", Leg: legAzure, Backends: serve, Services: []string{
			"azure/dns", "azure/virtualmachines", "azure/vnet",
		}},
		{Name: "azure-containers-events", Leg: legAzure, Backends: serve, Services: []string{
			"azure/acr", "azure/aks", "azure/eventgrid", "azure/iothub", "azure/servicebus",
		}},
		{Name: "azure-core", Leg: legAzure, Backends: serve, Services: []string{
			"azure/blobstorage", "azure/keyvault", "azure/operations", "azure/propertyoverlay", "azure/resourcegroups",
			"azure/rpregistration", "azure/servicebus", "azure/vnet",
		}},
		{Name: "azure-core-enforce-auth", Fixture: "azure-core", EnforceAuth: true, Leg: legAzure, Backends: serve},
		{Name: "azure-cosmosdb", Leg: legAzure, Backends: serve, Services: []string{"azure/cosmosdb"}},
		{Name: "azure-deployment", Leg: legAzure, Backends: serve, Services: []string{"azure/armdeployments", "azure/vnet"}},
		{Name: "azure-disk", Leg: legAzure, Backends: serve, Steps: stepsWithoutImport(), Services: []string{"azure/virtualmachines"}},
		{Name: "azure-eventgrid", Leg: legAzure, Backends: serve, Services: []string{"azure/blobstorage", "azure/eventgrid"}},
		{Name: "azure-eventhub", Leg: legAzure, Backends: serve, Services: []string{"azure/eventhub"}},
		{Name: "azure-vm-network", Leg: legAzure, Backends: serve, Services: []string{"azure/virtualmachines", "azure/vnet"}},
		{Name: "azure-servicebus", Leg: legAzure, Backends: serve, Services: []string{"azure/servicebus"}},
		{Name: "azure-synapse", Leg: legAzure, Backends: serve, Services: []string{"azure/blobstorage", "azure/synapse"}},
		{Name: "azure-kusto", Leg: legAzure, Backends: serve, Services: []string{"azure/kusto"}},
		{Name: "azure-tablestorage", Leg: legAzure, Backends: serve, Services: []string{"azure/blobstorage", "azure/tablestorage"}},
		{Name: "basic", Leg: legAWS, Backends: both, Services: []string{"aws/iam", "aws@<region>/dynamodb", "aws@<region>/s3"}},
		{Name: "basic-enforce-auth", Fixture: "basic", EnforceAuth: true, Leg: legAWS, Backends: serve},
		{Name: "cloudwatch-alarms", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/cloudwatch"}},
		{Name: "cloudwatch-logs", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/cloudwatchlogs", "aws@<region>/kms"}},
		{Name: "codeartifact", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/codeartifact", "aws@<region>/kms"}},
		{Name: "core-services", Leg: legAWS, Backends: both, Services: []string{
			"aws@<region>/cloudwatch", "aws@<region>/kms", "aws@<region>/secretsmanager", "aws@<region>/sns", "aws@<region>/ssm",
		}},
		{Name: "databricks-core", Leg: legAzure, Backends: serve},
		{Name: "databricks-files", Leg: legAzure, Backends: serve, Steps: stepsWithoutImport(), Services: []string{"azure/databricks"}},
		{Name: "databricks-pipelines", Leg: legAzure, Backends: serve, Services: []string{"azure/databricks"}},
		{Name: "databricks-scim", Leg: legAzure, Backends: serve, Services: []string{"azure/databricks"}},
		{Name: "databricks-secrets", Leg: legAzure, Backends: serve, Steps: stepsWithoutImport(), Services: []string{
			"azure/databricks",
		}},
		{Name: "databricks-sql", Leg: legAzure, Backends: serve, Services: []string{"azure/databricks"}},
		{Name: "databricks-uc", Leg: legAzure, Backends: serve, Services: []string{"azure/databricks"}},
		{Name: "ecr", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/ecr"}},
		{Name: "ecr-enforce-auth", Fixture: "ecr", EnforceAuth: true, Leg: legAWS, Backends: serve},
		{Name: "gcp-cloudbilling", Leg: legGCP, Backends: serve, Services: []string{"gcp/cloudbilling", "gcp/resourcemanager"}},
		{Name: "gcp-cloudasset", Leg: legGCP, Backends: serve, Steps: stepsWithoutImport(), Services: []string{
			"gcp/cloudasset", "gcp/pubsub",
		}},
		{Name: "gcp-compute", Leg: legGCP, Backends: serve, Services: []string{"gcp/gce", "gcp/vpc"}},
		{Name: "gcp-compute-network", Leg: legGCP, Backends: serve, Services: []string{"gcp/gce", "gcp/vpc"}},
		{Name: "gcp-conflicts", Leg: legGCP, Backends: serve, Services: []string{"gcp/gce", "gcp/gcs", "gcp/vpc"}},
		{Name: "gcp-core", Leg: legGCP, Backends: serve, Services: []string{
			"gcp/cloudsql", "gcp/gcs", "gcp/operations", "gcp/pubsub", "gcp/vpc",
		}},
		{Name: "gcp-filestore", Leg: legGCP, Backends: serve, Services: []string{"gcp/filestore"}},
		{Name: "gcp-lro-provider-only", Leg: legGCP, Backends: serve, Services: []string{
			"gcp/clouddns", "gcp/gce", "gcp/gke", "gcp/spanner",
		}},
		{Name: "gcp-firestore", Leg: legGCP, Backends: serve, Services: []string{"gcp/firestore"}},
		{Name: "gcp-lro-providers", Leg: legGCP, Backends: serve, Services: []string{
			"gcp/apigateway", "gcp/certificatemanager", "gcp/datastream", "gcp/privateca", "gcp/workflows",
		}},
		{Name: "gcp-lro-services", Leg: legGCP, Backends: serve, Services: []string{
			"gcp/alloydb", "gcp/artifactregistry", "gcp/cloudfunctions", "gcp/cloudrun", "gcp/eventarc", "gcp/memorystore",
			"gcp/pubsub",
		}},
		{Name: "gcp-project", Leg: legGCP, Backends: serve, Services: []string{"gcp/resourcemanager"}},
		{Name: "gcp-services", Leg: legGCP, Backends: serve, Services: []string{
			"gcp/cloudsql", "gcp/gce", "gcp/gcs", "gcp/gke", "gcp/pubsub", "gcp/vpc",
		}},
		{Name: "gcp-pubsub", Leg: legGCP, Backends: serve, Services: []string{"gcp/pubsub"}},
		{Name: "gcp-serviceusage", Leg: legGCP, Backends: serve, Services: []string{"gcp/serviceusage"}},
		{Name: "gcp-servicenetworking", Leg: legGCP, Backends: serve, Services: []string{"gcp/servicenetworking", "gcp/vpc"}},
		{Name: "k8s-core", Leg: legK8s, Backends: serve, Services: []string{
			"aws@<region>/cloudwatch", "aws@<region>/eks", "kubernetes/dataplane",
		}},
		{Name: "networking", Leg: legAWS, Backends: both, Services: []string{"aws@<region>/vpc"}},
		{Name: "oci-core", Leg: legOCI, Backends: serve, Services: []string{
			"oci/compute", "oci/identity", "oci/logging", "oci/monitoring", "oci/notifications", "oci/objectstorage",
			"oci/operations", "oci/vcn",
		}},
		{Name: "oci-core-enforce-auth", Fixture: "oci-core", EnforceAuth: true, Leg: legOCI, Backends: serve},
		{Name: "s3-bucket-metric", Leg: legAWS, Backends: serve, Services: []string{"aws@<region>/cloudwatch", "aws@<region>/s3"}},
	}
}

// stepsWithoutImport are the steps of a row whose resource has an argument
// that an import cannot read back and that forces a new resource, so the plan
// after an import is never empty, on the real cloud too: the filename of a
// Lambda layer version, the feed_id and billing_project of an asset feed, the
// source of an Azure snapshot, the lifetime_seconds of a Databricks token, the
// content_base64 of a DBFS file.
func stepsWithoutImport() []step {
	return slices.DeleteFunc(allSteps(), func(s step) bool { return s == stepImport })
}

// externalKeySteps are the steps of the aws-kms-external row. An import cannot
// read back key material, which forces a new key, so the plan after an import
// is never empty, on real AWS too.
func externalKeySteps() []step {
	return slices.DeleteFunc(allSteps(), func(s step) bool { return s == stepImport })
}

// quotaSteps are the steps of the aws-servicequotas row. While a request is
// open AWS takes no second one for the quota, so there is no in-place update.
// An import has no request id, so it reads the applied value and not the
// requested one, and a destroy leaves the quota and its history in place, so
// an import after it finds the quota. All three are the same on real AWS.
func quotaSteps() []step {
	return []step{stepInit, stepApply, stepPlan, stepSnapshotRestore, stepPersistRestart, stepDestroy}
}

// specialFixtures are fixture directories another test runs, by test name.
func specialFixtures() map[string]string {
	return map[string]string{"wrapper": "TestCloudemuTfWrapperIsIdempotent"}
}

// TestTerraformLifecycle drives every fixture through its lifecycle on each
// backend: TestTerraformLifecycle/<row>/<backend>/<step>.
// TestTerraformLifecycle runs the rows in parallel (go test -parallel): each
// row and backend has its own server and work directory.
func TestTerraformLifecycle(t *testing.T) {
	// tofu init writes the shared plugin cache, so only one runs at a time.
	var initMu sync.Mutex

	for _, row := range lifecycleRows() {
		t.Run(row.Name, func(t *testing.T) {
			onTFLeg(t, row.Leg)
			onTFHalf(t, row.Name)

			skipOnHost(t, row.Leg)

			t.Parallel()

			bin := tfBinary(t)

			for _, b := range row.Backends {
				t.Run(string(b), func(t *testing.T) {
					onTFBackend(t, b)

					t.Parallel()

					runLifecycle(t, bin, row, b, &initMu)
				})
			}
		})
	}
}

func runLifecycle(t *testing.T, bin string, row lifecycleRow, b backend, initMu *sync.Mutex) {
	t.Helper()

	tg := startTarget(t, row, b)
	w := newWorkdir(t, bin, row, tg, initMu)

	for _, s := range row.steps(b) {
		ok := t.Run(string(s), func(t *testing.T) {
			servetest.Expect(t, row.Gaps[s], string(s), func() error { return w.run(t, s) })
		})
		if !ok {
			t.Logf("step %s failed: the later steps of %s/%s do not run", s, row.Name, b)

			return
		}
	}
}

// target is the CloudEmu a row's Terraform points at.
type target struct {
	url  map[servetest.Cloud]string
	inst *servetest.Instance // nil for the in-process backend
}

func startTarget(t *testing.T, row lifecycleRow, b backend) *target {
	t.Helper()

	if b == backendInProcess {
		srv := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
		t.Cleanup(srv.Close)

		return &target{url: map[servetest.Cloud]string{servetest.AWS: srv.URL}}
	}

	opts := append([]servetest.Option{
		servetest.WithLeg(serveLeg(row.Leg)),
		servetest.WithProviders(legClouds(row.Leg)...),
		servetest.WithPersist("on-shutdown"),
	}, servetest.WithFlags(row.Flags...))

	if row.EnforceAuth {
		opts = append(opts, servetest.WithEnforceAuth(""))
	}

	inst := servetest.Start(t, opts...)

	return &target{url: inst.URL, inst: inst}
}

// serveLeg maps a Terraform leg to the Real-user leg of its serve instance.
func serveLeg(leg string) servetest.Leg {
	switch leg {
	case legAWS:
		return servetest.LegAWS
	case legAzure:
		return servetest.LegAzure
	case legGCP:
		return servetest.LegGCP
	default:
		return servetest.LegOther
	}
}

// legClouds lists the listeners a leg's fixtures call. The k8s leg makes its
// cluster through EKS.
func legClouds(leg string) []servetest.Cloud {
	switch leg {
	case legAzure:
		return []servetest.Cloud{servetest.Azure}
	case legGCP:
		return []servetest.Cloud{servetest.GCP}
	case legK8s:
		return []servetest.Cloud{servetest.AWS, servetest.K8s}
	case legOCI:
		return []servetest.Cloud{servetest.OCI}
	default:
		return []servetest.Cloud{servetest.AWS}
	}
}

// azureSubscription is the subscription serve's Azure listener serves by
// default (--azure-subscription).
const azureSubscription = "00000000-0000-0000-0000-000000000000"

// legVars returns the variables a leg's provider blocks read.
func legVars(t *testing.T, leg string, tg *target) map[string]string {
	t.Helper()

	switch leg {
	case legAzure:
		return map[string]string{
			"metadata_host":   strings.TrimPrefix(tg.url[servetest.Azure], "https://"),
			"subscription_id": azureSubscription,
		}
	case legGCP:
		return map[string]string{"endpoint": tg.url[servetest.GCP]}
	case legK8s:
		return eksClusterVars(t, tg)
	case legOCI:
		return ociVars(t, tg)
	default:
		return map[string]string{"endpoint": tg.url[servetest.AWS]}
	}
}

// seedAWSKey registers an IAM access key through /_cloudemu/seed, the only way
// to get the first key under --enforce-auth, and returns the variables that
// make the provider sign with it.
func seedAWSKey(t *testing.T, tg *target) map[string]string {
	t.Helper()

	const (
		id     = "AKIATERRAFORMSEED001"
		secret = "terraform-seeded-secret"
	)

	require.NoError(t, tg.inst.Admin().Seed(t.Context(), map[string]any{"iamUsers": []map[string]any{{
		"name":       "terraform",
		"accessKeys": []map[string]string{{"accessKeyId": id, "secretAccessKey": secret}},
	}}}))

	return map[string]string{"access_key": id, "secret_key": secret}
}

// legEnv is the environment a leg's providers need after init. azurerm
// verifies TLS, reads the CA serve's Azure listener uses from SSL_CERT_FILE and
// reaches data-plane hosts through startAzureProxy. The oracle/oci provider
// takes its endpoints from CLIENT_HOST_OVERRIDES.
func legEnv(t *testing.T, leg string, tg *target) map[string]string {
	t.Helper()

	switch leg {
	case legAzure:
		ca := filepath.Join(t.TempDir(), "azure-ca.pem")
		require.NoError(t, os.WriteFile(ca, []byte(tg.inst.AzureCA), 0o600))

		proxy := startAzureProxy(t, tg.url[servetest.Azure])

		return map[string]string{"SSL_CERT_FILE": ca, "HTTPS_PROXY": proxy, "https_proxy": proxy}
	case legOCI:
		return map[string]string{"CLIENT_HOST_OVERRIDES": ociHostOverrides(tg.url[servetest.OCI])}
	default:
		return nil
	}
}

// startAzureProxy is the HTTPS proxy of the azure leg. azurerm dials some
// data-plane hosts itself (a new Key Vault's https://<vault>.vault.azure.net/)
// through the proxy in its environment. This one tunnels every CONNECT to
// serve's Azure listener, whatever host was asked for, so nothing can reach
// real Azure; serve routes the request by its Host.
func startAzureProxy(t *testing.T, azureURL string) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	upstream := strings.TrimPrefix(azureURL, "https://")

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		conns []net.Conn
	)

	t.Cleanup(func() {
		ln.Close()

		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()

		wg.Wait()
	})

	wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}

			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()

			wg.Go(func() { tunnel(c, upstream) })
		}
	})

	return "http://" + ln.Addr().String()
}

// tunnel answers one CONNECT and copies bytes both ways until either side
// closes.
func tunnel(c net.Conn, upstream string) {
	defer c.Close()

	br := bufio.NewReader(c)

	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")

		return
	}

	u, err := net.Dial("tcp", upstream)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")

		return
	}
	defer u.Close()

	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}

	done := make(chan struct{}, 2)

	go func() { _, _ = io.Copy(u, br); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, u); done <- struct{}{} }()

	<-done
}

// skipOnHost skips a leg the host cannot run. Go on macOS verifies TLS with
// the system keychain and ignores SSL_CERT_FILE, so azurerm cannot trust the
// Azure listener's certificate there; CI runs the leg on Linux, where a skip
// would fail the job.
func skipOnHost(t *testing.T, leg string) {
	t.Helper()

	if leg == legAzure && runtime.GOOS == "darwin" {
		servetest.ToolUnusable(t, "tofu", "azurerm ignores SSL_CERT_FILE on macOS: run the azure leg on Linux")
	}
}

// eksCluster is the cluster the k8s leg's fixtures run on. The test makes it
// over the EKS REST API, as a user's own tooling would before Terraform runs.
const eksCluster = "cloudemu-tf-k8s"

// eksClusterVars creates the k8s leg's EKS cluster and returns the endpoint,
// CA and token its kubernetes provider block reads. serve does not check the
// token without --enforce-auth.
func eksClusterVars(t *testing.T, tg *target) map[string]string {
	t.Helper()

	ctx := t.Context()
	hc := tg.inst.HTTPClient()
	base := tg.url[servetest.AWS] + "/clusters"
	body := `{"name":"` + eksCluster + `","roleArn":"arn:aws:iam::123456789012:role/eks",` +
		`"resourcesVpcConfig":{"subnetIds":["subnet-a","subnet-b"]}}`

	_, err := httpJSON(ctx, hc, http.MethodPost, base, body)
	require.NoError(t, err, "CreateCluster")

	out, err := httpJSON(ctx, hc, http.MethodGet, base+"/"+eksCluster, "")
	require.NoError(t, err, "DescribeCluster")

	var desc struct {
		Cluster struct {
			Endpoint             string `json:"endpoint"`
			CertificateAuthority struct {
				Data string `json:"data"`
			} `json:"certificateAuthority"`
		} `json:"cluster"`
	}

	require.NoError(t, json.Unmarshal(out, &desc))

	ca, err := base64.StdEncoding.DecodeString(desc.Cluster.CertificateAuthority.Data)
	require.NoError(t, err, "certificateAuthority.data")

	return map[string]string{"host": desc.Cluster.Endpoint, "cluster_ca_certificate": string(ca), "token": "cloudemu"}
}

// httpJSON sends one JSON request and returns the body of a 2xx answer.
func httpJSON(ctx context.Context, hc *http.Client, method, url, body string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%s %s: status %d: %s", method, url, resp.StatusCode, out)
	}

	return out, nil
}

// ociVars writes the API signing key the oracle/oci provider signs with and
// returns its path and fingerprint. The seeded user of the fixtures holds it, as
// serve checks the signature under --enforce-auth.
func ociVars(t *testing.T, tg *target) map[string]string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, ociKeyBits)
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	sum := md5.Sum(der) //nolint:gosec // the OCI key fingerprint is defined as MD5
	hexes := make([]string, len(sum))

	for i, b := range sum {
		hexes[i] = hex.EncodeToString([]byte{b})
	}

	path := filepath.Join(t.TempDir(), "oci_api_key.pem")
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	require.NoError(t, os.WriteFile(path, pemKey, 0o600))

	require.NoError(t, tg.inst.Admin().Seed(t.Context(), map[string]any{"ociUsers": []map[string]any{{
		"id": "ocid1.user.oc1..aaaaaaaacloudemuterraform", "name": "terraform",
		"apiKeys": []string{string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))},
	}}}))

	return map[string]string{"private_key_path": path, "fingerprint": strings.Join(hexes, ":")}
}

const ociKeyBits = 2048

// ociClients are the oracle/oci SDK clients the oci leg's fixtures use.
func ociClients() []string {
	return []string{
		"oci_core.VirtualNetworkClient", "oci_identity.IdentityClient",
		"oci_logging.LoggingManagementClient", "oci_monitoring.MonitoringClient", "oci_object_storage.ObjectStorageClient",
		"oci_ons.NotificationControlPlaneClient",
	}
}

// ociHostOverrides points every client the fixtures use at serve, in the
// provider's <package>.<client>=<url>;... format.
func ociHostOverrides(url string) string {
	out := make([]string, 0, len(ociClients()))
	for _, c := range ociClients() {
		out = append(out, c+"="+url)
	}

	return strings.Join(out, ";")
}

// Values of the tag_value variable every fixture reads: apply uses v1, the
// update step and everything after it v2.
const (
	tagBefore = "v1"
	tagAfter  = "v2"
)

// workdir is one row's Terraform working directory on one backend.
type workdir struct {
	initMu *sync.Mutex
	bin    string
	row    lifecycleRow
	tg     *target
	tf     *tfexec.Terraform
	vars   map[string]string
	env    map[string]string // added to the environment after init
	tag    string
	// resources are the managed resources, recorded before destroy for
	// import-missing.
	resources []tfResource
}

func newWorkdir(t *testing.T, bin string, row lifecycleRow, tg *target, initMu *sync.Mutex) *workdir {
	t.Helper()

	w := &workdir{initMu: initMu, bin: bin, row: row, tg: tg, vars: legVars(t, row.Leg, tg), env: legEnv(t, row.Leg, tg), tag: tagBefore}

	if row.EnforceAuth && row.Leg == legAWS {
		maps.Copy(w.vars, seedAWSKey(t, tg))
	}

	w.tf = w.newTerraform(t, copyFixture(t, row.fixture()))

	return w
}

func (w *workdir) newTerraform(t *testing.T, dir string) *tfexec.Terraform {
	t.Helper()

	tf, err := tfexec.NewTerraform(dir, w.bin)
	require.NoError(t, err)

	return tf
}

func (w *workdir) run(t *testing.T, s step) error {
	ctx := t.Context()

	switch s {
	case stepInit:
		return w.init(ctx, t, w.tf)
	case stepApply:
		return w.tf.Apply(ctx, w.opts()...)
	case stepPlan, stepPlanAfterUpdate:
		return w.planNoChanges(ctx)
	case stepUpdate:
		return w.update(ctx)
	case stepImport:
		return w.reimport(ctx)
	case stepSnapshotRestore:
		return w.snapshotRestore(ctx)
	case stepPersistRestart:
		w.tg.inst.Restart(servetest.StopGraceful)

		if err := checkSavedState(w.tg.inst.StateFile); err != nil {
			return err
		}

		return w.planNoChanges(ctx)
	case stepDestroy:
		return w.destroy(ctx)
	case stepImportMissing:
		return w.importMissing(ctx, t)
	}

	return fmt.Errorf("unknown step %q", s)
}

// savedStateTries is how often checkSavedState reads: a save that runs
// meanwhile removes files the manifest it read first still names.
const savedStateTries = 5

// checkSavedState checks that the state directory of serve is whole and holds
// no file the state does not use.
func checkSavedState(file string) (err error) {
	for range savedStateTries {
		if _, err = persisttest.ReadState(file); err == nil {
			return nil
		}

		time.Sleep(200 * time.Millisecond)
	}

	return fmt.Errorf("saved state: %w", err)
}

// init runs tofu init with internet access, to download the providers the
// lock file pins, then confines every later command to 127.0.0.1.
func (w *workdir) init(ctx context.Context, t *testing.T, tf *tfexec.Terraform) error {
	if err := tf.SetEnv(tofuEnv(t, false)); err != nil {
		return err
	}

	w.initMu.Lock()
	err := tf.Init(ctx)
	w.initMu.Unlock()

	if err != nil {
		return err
	}

	env := tofuEnv(t, true)
	maps.Copy(env, w.env)

	return tf.SetEnv(env)
}

// opts are the -var options of every apply, plan, import and destroy.
func (w *workdir) opts() []tfexec.ApplyOption {
	var out []tfexec.ApplyOption
	for _, v := range w.varList() {
		out = append(out, v)
	}

	return out
}

func (w *workdir) varList() []*tfexec.VarOption {
	keys := make([]string, 0, len(w.vars))
	for k := range w.vars {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	out := make([]*tfexec.VarOption, 0, len(keys)+1)
	for _, k := range keys {
		out = append(out, tfexec.Var(k+"="+w.vars[k]))
	}

	return append(out, tfexec.Var("tag_value="+w.tag))
}

func (w *workdir) planOpts() []tfexec.PlanOption {
	var out []tfexec.PlanOption
	for _, v := range w.varList() {
		out = append(out, v)
	}

	return out
}

// planNoChanges fails with the plan output when the plan is not empty.
func (w *workdir) planNoChanges(ctx context.Context) error {
	changed, out, err := w.plan(ctx)
	if err != nil {
		return err
	}

	if changed {
		return fmt.Errorf("plan is not empty (perpetual diff):\n%s", out)
	}

	return nil
}

func (w *workdir) plan(ctx context.Context, extra ...tfexec.PlanOption) (changed bool, out string, err error) {
	var buf bytes.Buffer

	w.tf.SetStdout(&buf)
	defer w.tf.SetStdout(io.Discard)

	changed, err = w.tf.Plan(ctx, append(w.planOpts(), extra...)...)

	return changed, planSummary(buf.String()), err
}

// update applies tag_value v2. The plan before it must show the change, so a
// fixture that does not use the variable cannot pass the step.
func (w *workdir) update(ctx context.Context) error {
	w.tag = tagAfter

	changed, _, err := w.plan(ctx)
	if err != nil {
		return err
	}

	if !changed {
		return errors.New("tag_value v2 changes nothing: the fixture must use var.tag_value on a resource")
	}

	return w.tf.Apply(ctx, w.opts()...)
}

// tfResource is one managed resource of the state.
type tfResource struct {
	Address string
	Type    string
	ID      string
}

// managed lists the managed resources of the state with their import IDs.
func (w *workdir) managed(ctx context.Context) ([]tfResource, error) {
	raw, err := w.tf.StatePull(ctx)
	if err != nil {
		return nil, err
	}

	var st tfState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}

	var out []tfResource

	for _, r := range st.Resources {
		if r.Mode != "managed" {
			continue
		}

		for _, in := range r.Instances {
			addr := r.address(in.IndexKey)

			id, ierr := importID(r.Type, in.Attributes)
			if ierr != nil {
				return nil, fmt.Errorf("%s: %w", addr, ierr)
			}

			out = append(out, tfResource{Address: addr, Type: r.Type, ID: id})
		}
	}

	return out, nil
}

// tfState is the part of a version 4 state file the steps read.
type tfState struct {
	Resources []stateResource `json:"resources"`
}

type stateResource struct {
	Module    string `json:"module"`
	Mode      string `json:"mode"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Instances []struct {
		IndexKey   any            `json:"index_key"`
		Attributes map[string]any `json:"attributes"`
	} `json:"instances"`
}

// address is the resource address of one instance: module.x.type.name[key].
func (r stateResource) address(key any) string {
	addr := r.Type + "." + r.Name
	if r.Module != "" {
		addr = r.Module + "." + addr
	}

	switch k := key.(type) {
	case nil:
		return addr
	case string:
		return fmt.Sprintf("%s[%q]", addr, k)
	default:
		return fmt.Sprintf("%s[%v]", addr, k)
	}
}

// importIDFormats lists the resource types whose import ID is not their id
// attribute, as a template of attribute names, from each provider's import
// documentation. {name:base} is the last path segment of the attribute.
func importIDFormats() map[string]string {
	return map[string]string{
		"aws_cloudwatch_log_stream":    "{log_group_name}:{name}",
		"aws_ecs_cluster":              "{name}",
		"aws_kinesis_stream":           "{name}",
		"aws_route_table_association":  "{subnet_id}/{route_table_id}",
		"google_resource_manager_lien": "{parent:base}/{name}",
	}
}

var importAttr = regexp.MustCompile(`\{([a-z0-9_]+)(:base)?\}`)

func importID(typ string, values map[string]any) (string, error) {
	format, ok := importIDFormats()[typ]
	if !ok {
		format = "{id}"
	}

	var missing []string

	id := importAttr.ReplaceAllStringFunc(format, func(m string) string {
		name, base := strings.CutSuffix(m[1:len(m)-1], ":base")

		v, ok := values[name].(string)
		if !ok || v == "" {
			missing = append(missing, name)
		}

		if base {
			return v[strings.LastIndex(v, "/")+1:]
		}

		return v
	})

	if len(missing) > 0 {
		return "", fmt.Errorf("import ID %s: no value for %v", format, missing)
	}

	return id, nil
}

// notImportable lists the resource types whose provider has no importer:
// "tofu import" refuses them on the real cloud too.
func notImportable() []string { return []string{"google_workflows_workflow"} }

// reimport forgets every managed resource its provider can import and imports
// it again; the plan after it must be empty.
func (w *workdir) reimport(ctx context.Context) error {
	rs, err := w.managed(ctx)
	if err != nil {
		return err
	}

	if len(rs) == 0 {
		return errors.New("no managed resource in the state")
	}

	for _, r := range rs {
		if slices.Contains(notImportable(), r.Type) {
			continue
		}

		if err := w.tf.StateRm(ctx, r.Address); err != nil {
			return fmt.Errorf("state rm %s: %w", r.Address, err)
		}

		if err := w.tf.Import(ctx, r.Address, r.ID, w.importOpts()...); err != nil {
			return fmt.Errorf("import %s %s: %w", r.Address, r.ID, err)
		}
	}

	return w.planAfterImport(ctx)
}

// importIgnore lists, per resource type, the arguments the provider cannot
// read back from the API, so a plan right after an import sets them from the
// config on the real cloud too. The lists are the provider's own
// ImportStateVerifyIgnore lists, plus the Lambda source_code_hash, which the
// provider's read copies from the state.
func importIgnore() map[string][]string {
	return map[string][]string{
		"aws_ecr_repository":               {"force_delete"},
		"aws_instance":                     {"user_data_replace_on_change"},
		"aws_kinesis_stream":               {"enforce_consumer_deletion"},
		"aws_kms_key":                      {"bypass_policy_lockout_safety_check", "deletion_window_in_days"},
		"aws_lambda_function":              {"filename", "publish", "source_code_hash"},
		"aws_redshift_cluster":             {"apply_immediately", "final_snapshot_identifier", "master_password", "skip_final_snapshot"},
		"aws_secretsmanager_secret":        {"force_overwrite_replica_secret", "recovery_window_in_days"},
		"azurerm_redhat_openshift_cluster": {"service_principal.0.client_secret"},
		"azurerm_synapse_workspace":        {"sql_administrator_login_password"},
		"google_cloud_run_v2_service":      {"deletion_protection"},
		"google_container_cluster":         {"deletion_protection", "resource_labels"}, // its labels argument has another name
		"google_project":                   {"auto_create_network", "deletion_policy"},
		"google_project_service":           {"disable_dependent_services", "disable_on_destroy"},
		"google_firestore_database":        {"deletion_policy"},
		"google_sql_database_instance":     {"deletion_protection"},
		"google_storage_bucket":            {"force_destroy"},
		"kubernetes_deployment_v1":         {"wait_for_rollout"},
		"oci_identity_compartment":         {"enable_delete"},
	}
}

// importIgnored reports an argument of typ that importIgnore lists, or a
// value inside one. The google provider imports no labels on any resource:
// since v5 they are non-authoritative, and only effective_labels is read.
func importIgnored(typ, attr string) bool {
	ignored := importIgnore()[typ]
	if strings.HasPrefix(typ, "google_") {
		ignored = append(ignored, "labels", "terraform_labels")
	}

	for _, a := range ignored {
		if attr == a || strings.HasPrefix(attr, a+".") {
			return true
		}
	}

	return false
}

// planAfterImport wants an empty plan, except in-place updates of arguments
// importIgnore lists for the resource's type. Those are applied, as a user
// does after an import, and the plan after that must be empty.
func (w *workdir) planAfterImport(ctx context.Context) error {
	planFile := filepath.Join(w.tf.WorkingDir(), "import.tfplan")

	changed, out, err := w.plan(ctx, tfexec.Out(planFile))
	if err != nil || !changed {
		return err
	}

	if err := w.onlyWriteOnlyChanges(ctx, planFile, out); err != nil {
		return err
	}

	if err := w.tf.Apply(ctx, w.opts()...); err != nil {
		return fmt.Errorf("apply after import: %w", err)
	}

	return w.planNoChanges(ctx)
}

// onlyWriteOnlyChanges fails unless every change of the plan is an in-place
// update of arguments importIgnore lists.
func (w *workdir) onlyWriteOnlyChanges(ctx context.Context, planFile, out string) error {
	p, err := w.tf.ShowPlanFile(ctx, planFile)
	if err != nil {
		return err
	}

	var drift []string

	for _, rc := range p.ResourceChanges {
		if rc.Change == nil {
			continue
		}

		var acts []string
		for _, a := range rc.Change.Actions {
			acts = append(acts, string(a))
		}

		switch strings.Join(acts, ",") {
		case "no-op", "read":
			continue
		case "update":
		default:
			drift = append(drift, fmt.Sprintf("%s (%s)", rc.Address, strings.Join(acts, ",")))

			continue
		}

		for _, attr := range changedAttrs(rc.Change.Before, rc.Change.After, rc.Change.AfterUnknown) {
			if !importIgnored(rc.Type, attr) {
				drift = append(drift, rc.Address+"."+attr)
			}
		}
	}

	if len(drift) > 0 {
		return fmt.Errorf("plan after import changes %s (perpetual diff):\n%s", strings.Join(drift, ", "), out)
	}

	return nil
}

// changedAttrs lists the attributes whose planned value differs, as dotted
// paths (service_principal.0.client_secret). A value the update only
// recomputes (unknown after) is not a change of its own.
func changedAttrs(before, after, afterUnknown any) []string {
	var out []string

	diffPaths("", before, after, afterUnknown, &out)
	slices.Sort(out)

	return out
}

func diffPaths(path string, before, after, unknown any, out *[]string) {
	if unknown == true {
		return
	}

	join := func(k string) string {
		if path == "" {
			return k
		}

		return path + "." + k
	}

	switch b := before.(type) {
	case map[string]any:
		if a, ok := after.(map[string]any); ok {
			u, _ := unknown.(map[string]any)

			for k := range mergedKeys(b, a) {
				diffPaths(join(k), b[k], a[k], u[k], out)
			}

			return
		}
	case []any:
		if a, ok := after.([]any); ok && len(a) == len(b) {
			u, _ := unknown.([]any)

			for i := range b {
				var ui any
				if i < len(u) {
					ui = u[i]
				}

				diffPaths(join(strconv.Itoa(i)), b[i], a[i], ui, out)
			}

			return
		}
	}

	if !reflect.DeepEqual(before, after) {
		*out = append(*out, path)
	}
}

func mergedKeys(a, b map[string]any) map[string]bool {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}

	for k := range b {
		keys[k] = true
	}

	return keys
}

func (w *workdir) importOpts() []tfexec.ImportOption {
	var out []tfexec.ImportOption
	for _, v := range w.varList() {
		out = append(out, v)
	}

	return out
}

// snapshotRestore takes the admin snapshot, resets serve and restores the
// snapshot; Terraform must then see exactly what it wrote.
func (w *workdir) snapshotRestore(ctx context.Context) error {
	admin := w.tg.inst.Admin()

	snap, err := admin.Export(ctx)
	if err != nil {
		return err
	}

	if err := admin.Reset(ctx); err != nil {
		return err
	}

	empty, err := admin.Export(ctx)
	if err != nil {
		return err
	}

	changed, err := servetest.ChangedSegments(empty, snap)
	if err != nil {
		return err
	}

	for _, key := range w.row.Services {
		if !changed[key] {
			return fmt.Errorf("%s names snapshot key %s in Services, which its fixture does not write", w.row.Name, key)
		}
	}

	if code, body, err := admin.Restore(ctx, snap); err != nil {
		return fmt.Errorf("restore: status %d: %w: %s", code, err, body)
	}

	return w.planNoChanges(ctx)
}

// destroy records the managed resources for import-missing, then destroys.
func (w *workdir) destroy(ctx context.Context) error {
	rs, err := w.managed(ctx)
	if err != nil {
		return err
	}

	w.resources = rs

	var opts []tfexec.DestroyOption
	for _, v := range w.varList() {
		opts = append(opts, v)
	}

	return w.tf.Destroy(ctx, opts...)
}

// errNonExistent is the message tofu and terraform print when the provider
// reads nothing for the imported id.
const errNonExistent = "Cannot import non-existent remote object"

// importMissingErrors lists the resource types whose importer fails with a
// message of its own for an object that does not exist, before tofu sees an
// empty read.
func importMissingErrors() map[string]string {
	return map[string]string{
		// The importer finds the route table first; its not-found error is
		// the SDK's retry.NotFoundError text.
		"aws_route_table_association": "couldn't find resource",
		// The importer finds the stream by name first, with the same error.
		"aws_kinesis_stream": "couldn't find resource",
		// The databricks provider drops a missing object on a refresh only; an
		// import reports the API's error, "job 1 not found".
		"databricks_job": "not found",
		// Its importer reads the token list and clears the id of a token that
		// is not in it, which tofu reports as a provider error.
		"databricks_token": "missing an identifier during ImportResourceState",
		// The importer reads the cluster's SKU first and reports the API's
		// error. The resource group is destroyed too, and ARM checks it first.
		"azurerm_kubernetes_cluster": "unexpected status 404 (404 Not Found) with error: ResourceGroupNotFound",
		// The importer reads the VM first and reports its absence itself.
		"azurerm_virtual_machine_data_disk_attachment": "was not found therefore Data Disk Attachment cannot be imported",
		// The importer reads the VM first to check its operating system, with
		// the same API error.
		"azurerm_linux_virtual_machine": "unexpected status 404 (404 Not Found) with error: ResourceGroupNotFound",
		// The importer waits for the cluster to be at rest before the read and
		// reports the API's error.
		"google_container_cluster": "googleapi: Error 404: cluster",
		// The provider has no importer for it (see notImportable).
		"google_workflows_workflow": "doesn't support import",
	}
}

// outlivesDestroy lists the resource types a destroy only drops from the
// state, because the cloud's API has no delete for them.
func outlivesDestroy() []string {
	return []string{"google_billing_subaccount"}
}

// importMissing imports every destroyed resource into an empty workdir; each
// import must fail because the read finds nothing.
func (w *workdir) importMissing(ctx context.Context, t *testing.T) error {
	if len(w.resources) == 0 {
		return errors.New("no resource recorded at destroy")
	}

	tf := w.newTerraform(t, copyFixture(t, w.row.fixture()))
	if err := w.init(ctx, t, tf); err != nil {
		return err
	}

	var problems []string

	for _, r := range w.resources {
		if slices.Contains(outlivesDestroy(), r.Type) {
			continue
		}

		want, ok := importMissingErrors()[r.Type]
		if !ok {
			want = errNonExistent
		}

		err := tf.Import(ctx, r.Address, r.ID, w.importOpts()...)

		switch {
		case err == nil:
			problems = append(problems, fmt.Sprintf("import %s %s succeeded after destroy", r.Address, r.ID))
		case !strings.Contains(err.Error(), want):
			problems = append(problems, fmt.Sprintf("import %s %s: want %q, got: %v", r.Address, r.ID, want, err))
		}
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}

	return nil
}

// tofuEnv is the whole environment of a tofu command: the parent's, minus
// every cloud credential and setting and the variables tfexec manages, plus
// the plugin cache. Offline commands get a dead proxy, so a provider that
// tries to leave 127.0.0.1 fails instead of reaching a real cloud.
func tofuEnv(t *testing.T, offline bool) map[string]string {
	t.Helper()

	env := map[string]string{}

	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if !cloudSetting(k) {
			env[k] = v
		}
	}

	for _, k := range tfexec.ProhibitedEnv(env) {
		delete(env, k)
	}

	env[envPluginCache] = pluginCacheDir(t)
	env["CHECKPOINT_DISABLE"] = "1"

	if offline {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env[k] = "http://127.0.0.1:9"
		}

		env["NO_PROXY"], env["no_proxy"] = "127.0.0.1,localhost", "127.0.0.1,localhost"
	}

	return env
}

// cloudSetting reports an environment variable that could point a provider
// at a real cloud account.
func cloudSetting(k string) bool {
	for _, p := range []string{"AWS_", "AZURE_", "ARM_", "GOOGLE_", "CLOUDSDK_", "OCI_", "DATABRICKS_", "KUBE"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}

	return false
}

// planSummary keeps the resource lines of a plan, so an error shows what
// drifted without the whole document.
func planSummary(out string) string {
	var b strings.Builder

	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}

	return b.String()
}

// TestGuardEveryFixtureRuns keeps every fixture in a CI leg: each directory
// under fixtures/ is a row of TestTerraformLifecycle with a known leg (or a
// special fixture another test runs), every row's backends and steps are
// valid, a row leaves out no step but optionalSteps, each backend of a row
// runs in exactly one leg of the Terraform
// matrix in ci.yml, and every matrix leg runs a row. The fixture each
// Real-user leg runs on the image is a serve row of that leg. No test of the
// package skips except through servetest, whose markers the CI steps check,
// so no leg passes with its rows skipped.
func TestGuardEveryFixtureRuns(t *testing.T) {
	ci := ciLines(t)
	rows := lifecycleRows()

	problems := checkFixtureRows(t, rows, fixtureDirs(t), terraformMatrixLegs(t, ci))
	problems = append(problems, checkImageFixtures(rows, realUserImageFixtures(ci))...)
	problems = append(problems, checkPackageSkips(t)...)

	for _, p := range problems {
		t.Error(p)
	}
}

func checkFixtureRows(t *testing.T, rows []lifecycleRow, dirs, matrix []string) []string {
	t.Helper()

	var out []string

	for _, m := range matrix {
		if leg, _, ok := splitTFLeg(m); !ok || !slices.Contains(allLegs(), leg) {
			out = append(out, fmt.Sprintf("Terraform matrix leg %q is not <leg> or <leg>-<backend> with a leg of %v and a backend of %v",
				m, allLegs(), allBackends()))
		}
	}

	names := map[string]bool{}
	legRuns := map[string]int{}
	used := map[string]bool{}

	for _, r := range rows {
		if names[r.Name] {
			out = append(out, fmt.Sprintf("row %s is listed twice", r.Name))
		}

		names[r.Name] = true
		used[r.fixture()] = true

		for _, b := range r.Backends {
			in := matrixLegsRunning(matrix, r, b)
			if len(in) != 1 {
				out = append(out, fmt.Sprintf("row %s: backend %s of leg %q runs in %d legs of the Terraform matrix %v, want one",
					r.Name, b, r.Leg, len(in), matrix))
			}

			for _, m := range in {
				legRuns[m]++
			}
		}

		out = append(out, checkRow(r, dirs)...)
	}

	special := specialFixtures()
	tests := testFuncs(t)

	for _, d := range dirs {
		test, isSpecial := special[d]

		switch {
		case isSpecial && !tests[test]:
			out = append(out, fmt.Sprintf("special fixture %s names %s, which does not exist", d, test))
		case !isSpecial && !used[d]:
			out = append(out, fmt.Sprintf("fixtures/%s is not a row of TestTerraformLifecycle", d))
		}
	}

	for _, leg := range matrix {
		if legRuns[leg] == 0 {
			out = append(out, fmt.Sprintf("the Terraform matrix leg %s runs no row", leg))
		}
	}

	return out
}

func allLegs() []string { return []string{legAWS, legAzure, legGCP, legK8s, legOCI} }

// matrixLegsRunning returns the matrix legs that run backend b of row r: its
// leg, the leg split to that backend, or the half of either with the row.
func matrixLegsRunning(matrix []string, r lifecycleRow, b backend) []string {
	var out []string

	for _, m := range matrix {
		_, half := rowset.CutHalf(m)
		if ml, mb, ok := splitTFLeg(m); ok && ml == r.Leg && (mb == "" || mb == b) && rowset.InHalf(half, r.Name) {
			out = append(out, m)
		}
	}

	return out
}

func checkRow(r lifecycleRow, dirs []string) []string {
	var out []string

	if !slices.Contains(dirs, r.fixture()) {
		out = append(out, fmt.Sprintf("row %s: no directory fixtures/%s", r.Name, r.fixture()))
	}

	if len(r.Backends) == 0 {
		out = append(out, fmt.Sprintf("row %s: no backend", r.Name))
	}

	for _, b := range r.Backends {
		if b != backendServe && (b != backendInProcess || r.Leg != legAWS || len(r.Flags) > 0 || r.EnforceAuth) {
			out = append(out, fmt.Sprintf("row %s: backend %q (in-process runs only AWS rows without serve flags)", r.Name, b))
		}
	}

	for _, s := range r.Steps {
		if !slices.Contains(allSteps(), s) {
			out = append(out, fmt.Sprintf("row %s: unknown step %q", r.Name, s))
		}
	}

	if r.Steps != nil {
		for _, s := range allSteps() {
			if !slices.Contains(r.Steps, s) && !slices.Contains(optionalSteps(), s) {
				out = append(out, fmt.Sprintf("row %s: leaves out step %q, which every resource can run", r.Name, s))
			}
		}
	}

	for s := range r.Gaps {
		if !slices.Contains(r.steps(backendServe), s) {
			out = append(out, fmt.Sprintf("row %s: a gap on step %q, which the row does not run", r.Name, s))
		}
	}

	return out
}

// optionalSteps are the steps a row may leave out, because some resources can't
// run them on the real cloud either: an argument no import reads back, or no
// in-place update. Everything else runs for every row: a step that fails today
// is a Gap.
func optionalSteps() []step {
	return []step{stepUpdate, stepPlanAfterUpdate, stepImport, stepImportMissing}
}

// checkImageFixtures wants every fixture each Real-user leg runs on the
// image (ci.yml's "<leg>) fixture='<row>|<row>' ;;" lines) to be a row of
// that leg with the serve backend: the step runs
// TestTerraformLifecycle/^(<rows>)$/serve/, which passes with nothing run
// when a row or its serve backend is missing.
func checkImageFixtures(rows []lifecycleRow, fixtures map[string][]string) []string {
	if len(fixtures) == 0 {
		return []string{"ci.yml: the Real-user Terraform step names no <leg>) fixture='<row>' ;; line"}
	}

	var out []string

	for _, leg := range slices.Sorted(maps.Keys(fixtures)) {
		for _, name := range fixtures[leg] {
			i := slices.IndexFunc(rows, func(r lifecycleRow) bool { return r.Name == name })

			switch {
			case i < 0:
				out = append(out, fmt.Sprintf("the Real-user %s leg runs fixture %s on the image, which is not a row", leg, name))
			case !slices.Contains(rows[i].Backends, backendServe):
				out = append(out, fmt.Sprintf("the Real-user %s leg runs row %s on the image, which has no serve backend", leg, name))
			case string(serveLeg(rows[i].Leg)) != leg:
				out = append(out, fmt.Sprintf("the Real-user %s leg runs row %s, which belongs to the %s leg", leg, name, serveLeg(rows[i].Leg)))
			}
		}
	}

	return out
}

// checkPackageSkips parses the package's test files for skips that bypass
// servetest.
func checkPackageSkips(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob("*_test.go")
	require.NoError(t, err)

	fset := token.NewFileSet()

	var out []string

	for _, name := range files {
		f, perr := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, perr)

		out = append(out, bareSkips(fset, f)...)
	}

	return out
}

// bareSkips finds a Skip, Skipf or SkipNow call that is not a servetest
// helper: only servetest's skips carry the marker the CI steps check.
func bareSkips(fset *token.FileSet, f *ast.File) []string {
	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !strings.HasPrefix(sel.Sel.Name, "Skip") {
			return true
		}

		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "servetest" {
			out = append(out, fmt.Sprintf("%s: skip through servetest (SkipOtherLeg, ToolUnusable, RequireTool) so the skip "+
				"carries a marker", fset.Position(call.Pos())))
		}

		return true
	})

	return out
}

func fixtureDirs(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir("fixtures")
	require.NoError(t, err)

	var out []string

	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}

	return out
}

// testFuncs is the set of Test functions of this package.
func testFuncs(t *testing.T) map[string]bool {
	t.Helper()

	files, err := filepath.Glob("*_test.go")
	require.NoError(t, err)

	out := map[string]bool{}
	decl := regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(t \*testing\.T\)`)

	for _, f := range files {
		b, rerr := os.ReadFile(f)
		require.NoError(t, rerr)

		for _, m := range decl.FindAllSubmatch(b, -1) {
			out[string(m[1])] = true
		}
	}

	return out
}

// terraformMatrixJob is the name of the per-leg job behind the
// "Contrib (terraform)" gate.
const terraformMatrixJob = "name: Terraform (${{ matrix.leg }})"

var (
	matrixLeg    = regexp.MustCompile(`^\s*leg: (?:\$\{\{ fromJSON\(needs\.changes\.outputs\.terraform_legs \|\| ')?\[([^\]]*)\]`)
	imageFixture = regexp.MustCompile(`^\s+([a-z0-9]+)\) fixture='([A-Za-z0-9_|-]+)' ;;\s*$`)
	topLevelJob  = regexp.MustCompile(`^  [A-Za-z0-9_-]+:\s*$`)
)

// ciLines reads ci.yml. The module has no YAML dependency, so the guard reads
// the few lines it needs as text.
func ciLines(t *testing.T) []string {
	t.Helper()

	root, err := servetest.RepoRoot()
	require.NoError(t, err)

	b, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	require.NoError(t, err)

	return strings.Split(string(b), "\n")
}

// terraformMatrixLegs reads the leg list of the Terraform matrix job.
func terraformMatrixLegs(t *testing.T, lines []string) []string {
	t.Helper()

	start := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSpace(l) == terraformMatrixJob })
	require.GreaterOrEqual(t, start, 0, "ci.yml has no job %q", terraformMatrixJob)

	for _, l := range lines[start+1:] {
		if topLevelJob.MatchString(l) {
			break
		}

		if m := matrixLeg.FindStringSubmatch(l); m != nil {
			var legs []string
			for _, v := range strings.Split(m[1], ",") {
				legs = append(legs, strings.Trim(v, ` "`))
			}

			return legs
		}
	}

	t.Fatalf("the %q job has no `leg: [...]` matrix line", terraformMatrixJob)

	return nil
}

// realUserImageFixtures maps each Real-user leg to the fixtures its
// Terraform step runs on the image.
func realUserImageFixtures(lines []string) map[string][]string {
	out := map[string][]string{}

	for _, l := range lines {
		if m := imageFixture.FindStringSubmatch(l); m != nil {
			out[m[1]] = strings.Split(m[2], "|")
		}
	}

	return out
}

// TestEveryFixtureRunsCatches proves the fixture guard reports an
// unlisted directory, an unknown leg, an oci row when oci is not in the
// matrix, a matrix leg without a row, a backend no leg or two legs run, a
// malformed matrix leg, an in-process row outside AWS, a gap on a step the
// row skips, a row that leaves out a step every resource can run, a Real-user image fixture that is not a serve row of its leg,
// and a skip that bypasses servetest.
func TestEveryFixtureRunsCatches(t *testing.T) {
	dirs := []string{"a", "wrapper"}
	matrix := []string{legAWS, "gcp"}
	ok := lifecycleRow{Name: "a", Leg: legAWS, Backends: []backend{backendServe}}
	both := lifecycleRow{Name: "a", Leg: legAWS, Backends: []backend{backendInProcess, backendServe}}

	for _, valid := range [][]string{{legAWS}, {"aws-inprocess", "aws-serve"}} {
		if p := checkFixtureRows(t, []lifecycleRow{both}, dirs, valid); len(p) > 0 {
			t.Fatalf("a valid table with matrix %v fails: %v", valid, p)
		}
	}

	for name, tc := range map[string]struct {
		rows   []lifecycleRow
		dirs   []string
		matrix []string
		want   string
	}{
		"unlisted-dir": {[]lifecycleRow{ok}, append(dirs, "b"), matrix, "fixtures/b is not a row"},
		"unknown-leg":  {[]lifecycleRow{{Name: "a", Leg: "mars", Backends: []backend{backendServe}}}, dirs, matrix, `leg "mars"`},
		"oci-off-matrix": {[]lifecycleRow{ok, {Name: "o", Fixture: "a", Leg: legOCI, Backends: []backend{backendServe}}},
			dirs, matrix, `of leg "oci" runs in 0 legs`},
		"leg-uncovered":     {[]lifecycleRow{ok}, dirs, matrix, "matrix leg gcp runs no row"},
		"split-uncovered":   {[]lifecycleRow{both}, dirs, []string{"aws-serve"}, `backend inprocess of leg "aws" runs in 0 legs`},
		"split-twice":       {[]lifecycleRow{both}, dirs, []string{legAWS, "aws-serve"}, `backend serve of leg "aws" runs in 2 legs`},
		"half-missing":      {[]lifecycleRow{ok}, dirs, []string{"aws-serve-1"}, `backend serve of leg "aws" runs in 0 legs`},
		"half-twice":        {[]lifecycleRow{ok}, dirs, []string{"aws-serve-2", "aws-serve"}, `backend serve of leg "aws" runs in 2 legs`},
		"half-empty":        {[]lifecycleRow{ok}, dirs, []string{"aws-serve-1", "aws-serve-2"}, "matrix leg aws-serve-1 runs no row"},
		"split-bad-backend": {[]lifecycleRow{both}, dirs, []string{legAWS, "aws-docker"}, `matrix leg "aws-docker" is not`},
		"split-bad-leg":     {[]lifecycleRow{both}, dirs, []string{legAWS, "mars-serve"}, `matrix leg "mars-serve" is not`},
		"inprocess-gcp": {[]lifecycleRow{ok, {Name: "g", Fixture: "a", Leg: "gcp", Backends: []backend{backendInProcess}}},
			dirs, matrix, "in-process"},
		"gap-off-step": {[]lifecycleRow{ok, {Name: "a-x", Fixture: "a", Leg: "gcp", Backends: []backend{backendServe},
			Steps: []step{stepInit}, Gaps: map[step]*servetest.Gap{stepDestroy: {}}}}, dirs, matrix, "does not run"},
		"no-restore-step": {[]lifecycleRow{ok, {Name: "a-x", Fixture: "a", Leg: "gcp", Backends: []backend{backendServe},
			Steps: []step{stepInit, stepApply, stepPlan, stepPersistRestart, stepDestroy}}}, dirs, matrix, `leaves out step "snapshot-restore"`},
		"missing-dir": {[]lifecycleRow{ok, {Name: "c", Leg: "gcp", Backends: []backend{backendServe}}}, dirs, matrix, "no directory fixtures/c"},
	} {
		t.Run(name, func(t *testing.T) {
			p := checkFixtureRows(t, tc.rows, tc.dirs, tc.matrix)
			require.Contains(t, strings.Join(p, "\n"), tc.want)
		})
	}

	t.Run("image-fixtures", func(t *testing.T) {
		inproc := lifecycleRow{Name: "i", Leg: legAWS, Backends: []backend{backendInProcess}}
		k8s := lifecycleRow{Name: "k", Leg: legK8s, Backends: []backend{backendServe}}
		oci := lifecycleRow{Name: "o", Leg: legOCI, Backends: []backend{backendServe}}
		rows := []lifecycleRow{ok, inproc, k8s, oci}

		require.Empty(t, checkImageFixtures(rows, map[string][]string{"aws": {"a"}, "other": {"k", "o"}}))
		require.Equal(t, map[string][]string{"other": {"k", "o"}}, realUserImageFixtures([]string{"    other) fixture='k|o' ;;"}))

		for want, fixtures := range map[string]map[string][]string{
			"names no":             {},
			"which is not a row":   {"aws": {"gone"}},
			"has no serve":         {"aws": {"i"}},
			"belongs to the aws":   {"other": {"k", "a"}},
			"belongs to the other": {"aws": {"k"}},
		} {
			require.Contains(t, strings.Join(checkImageFixtures(rows, fixtures), "\n"), want)
		}
	})

	t.Run("bare-skips", func(t *testing.T) {
		const src = `package p
func a(t *testing.T) { servetest.SkipOtherLeg(t, "x", "y"); servetest.ToolUnusable(t, "tofu", "z") }
func b(t *testing.T) { t.Skip("no marker") }
func c(t *testing.T) { t.Skipf("%s", "no marker") }
`
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p_test.go", src, 0)
		require.NoError(t, err)

		got := bareSkips(fset, f)
		require.Len(t, got, 2, "%v", got)
		require.Contains(t, got[0], "p_test.go:3")
		require.Contains(t, got[1], "p_test.go:4")
	})

	t.Run("tf-leg-values", func(t *testing.T) {
		for v, want := range map[string]bool{"": true, "aws": true, "aws-serve": true, "aws-inprocess": true, "aws-serve-2": true, "aws-docker": false,
			"aws-serve-3": false} {
			_, _, got := splitTFLeg(v)
			require.Equal(t, want, got, v)
		}
	})
}
