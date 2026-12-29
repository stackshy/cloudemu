package lro_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	acmdriver "github.com/stackshy/cloudemu/v2/services/accesscontextmanager/driver"
	agdriver "github.com/stackshy/cloudemu/v2/services/apigatewaygcp/driver"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
	cddriver "github.com/stackshy/cloudemu/v2/services/clouddeploy/driver"
	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
	cmpdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafusion/driver"
	dpdriver "github.com/stackshy/cloudemu/v2/services/dataplex/driver"
	dsdriver "github.com/stackshy/cloudemu/v2/services/datastream/driver"
	gkbdriver "github.com/stackshy/cloudemu/v2/services/gkebackup/driver"
	ghdriver "github.com/stackshy/cloudemu/v2/services/gkehub/driver"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
	nccdriver "github.com/stackshy/cloudemu/v2/services/networkconnectivity/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	pcadriver "github.com/stackshy/cloudemu/v2/services/privateca/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
	wfdriver "github.com/stackshy/cloudemu/v2/services/workflows/driver"
)

// pathPCall creates and deletes one resource of a service whose provider
// records its operations itself.
type pathPCall struct {
	service string
	// name is the resource below the location, message the type of the create's
	// response below google.cloud.
	name, message string
	// emptyDelete is a delete that answers google.protobuf.Empty, not nothing.
	emptyDelete bool
	create, del func(ctx context.Context, p *gcp.Provider) error
}

// TestPathPOperationsAfterRestore creates and deletes through the library and
// polls both operations, with a longrunning client, on a server that has only
// the restored records: the create still reports the resource.
func TestPathPOperationsAfterRestore(t *testing.T) {
	for _, c := range append(pathPCalls(), pathPLocationCalls()...) {
		t.Run(c.service, func(t *testing.T) {
			src := gcp.New(config.WithProjectID("demo"), config.WithRegion("us-central1"))

			for _, call := range []func(context.Context, *gcp.Provider) error{c.create, c.del} {
				if err := call(t.Context(), src); err != nil {
					t.Fatal(err)
				}
			}

			ops, err := src.Operations.ListOperations(t.Context(), restoreParent, opdriver.Filter{Service: c.service})
			if err != nil || len(ops) != 2 {
				t.Fatalf("operations = %+v, %v; want a create and a delete", ops, err)
			}

			poll := restoredOperations(t, src)

			created, err := poll.Get(ops[0].Name).Context(t.Context()).Do()
			if err != nil || !created.Done {
				t.Fatalf("poll create = %+v, %v; want it done", created, err)
			}

			checkResource(t, created.Response, "type.googleapis.com/google.cloud."+c.message, restoreParent+"/"+c.name)

			deleted, err := poll.Get(ops[1].Name).Context(t.Context()).Do()
			if err != nil || !deleted.Done {
				t.Fatalf("poll delete = %+v, %v; want it done", deleted, err)
			}

			if c.emptyDelete {
				checkResource(t, deleted.Response, "type.googleapis.com/google.protobuf.Empty", "")
			} else if deleted.Response != nil {
				t.Errorf("delete response = %s, want none", deleted.Response)
			}
		})
	}
}

func checkResource(t *testing.T, raw []byte, typeURL, name string) {
	t.Helper()

	var got struct {
		Type string `json:"@type"`
		Name string `json:"name"`
	}

	if err := json.Unmarshal(raw, &got); err != nil || got.Type != typeURL || got.Name != name {
		t.Errorf("response = %s, %v; want a %s named %q", raw, err, typeURL, name)
	}
}

// TestRootOperationAfterRestore polls an Access Context Manager operation,
// which has no project and which its own handler answers.
func TestRootOperationAfterRestore(t *testing.T) {
	src := gcp.New(config.WithGCPProjects("demo"))

	policy, op, err := src.AccessContextManager.CreatePolicy(t.Context(), &acmdriver.PolicyConfig{
		Fields: map[string]json.RawMessage{"parent": json.RawMessage(`"organizations/1"`), "title": json.RawMessage(`"p"`)},
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := getRestored(t, src, "/v1/"+op.Name)

	var got struct {
		Done     bool            `json:"done"`
		Response json.RawMessage `json:"response"`
	}

	if err := json.Unmarshal(resp, &got); err != nil || !got.Done {
		t.Fatalf("poll = %s, %v; want it done", resp, err)
	}

	checkResource(t, got.Response, "type.googleapis.com/google.identity.accesscontextmanager.v1.AccessPolicy", "accessPolicies/"+policy.Number)
}

// TestBetaOperationAfterRestore polls an API Gateway operation at the base
// path of the google-beta provider, whose responses are v1beta messages.
func TestBetaOperationAfterRestore(t *testing.T) {
	src := gcp.New(config.WithGCPProjects("demo"))

	_, op, err := src.APIGateway.CreateAPI(t.Context(), &agdriver.Config{Project: "demo", Location: "global", ID: "a"})
	if err != nil {
		t.Fatal(err)
	}

	resp := getRestored(t, src, "/v1beta/"+op.Name)

	var got struct {
		Response json.RawMessage `json:"response"`
	}

	if err := json.Unmarshal(resp, &got); err != nil {
		t.Fatalf("poll = %s, %v", resp, err)
	}

	checkResource(t, got.Response, "type.googleapis.com/google.cloud.apigateway.v1beta.Api", "projects/demo/locations/global/apis/a")
}

// getRestored reads path on a server whose provider got only the operation
// records of src.
func getRestored(t *testing.T, src *gcp.Provider, path string) []byte {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(restoredProvider(t, src)))
	t.Cleanup(ts.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s, %v", path, resp.StatusCode, body, err)
	}

	return body
}

func pathPCalls() []pathPCall {
	return []pathPCall{
		{
			agdriver.OperationService, "apis/r1", "apigateway.v1.Api", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.APIGateway.CreateAPI(ctx, &agdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.APIGateway.DeleteAPI(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			bdrdriver.OperationService, "backupVaults/vault-1", "backupdr.v1.BackupVault", true,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.BackupDR.CreateBackupVault(ctx, &bdrdriver.BackupVaultConfig{
					Project: "demo", Location: "us-central1", ID: "vault-1", BackupMinimumEnforcedRetentionDuration: "86400s",
				})

				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.BackupDR.DeleteBackupVault(ctx, &bdrdriver.DeleteBackupVaultRequest{
					Project: "demo", Location: "us-central1", ID: "vault-1",
				})

				return err
			},
		},
		{
			cmdriver.OperationService, "certificateMaps/r1", "certificatemanager.v1.CertificateMap", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.CertificateManager.CreateCertificateMap(ctx, &cmdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.CertificateManager.DeleteCertificateMap(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			cddriver.OperationService, "targets/r1", "deploy.v1.Target", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.CloudDeploy.CreateTarget(ctx, &cddriver.Config{
					Project: "demo", Location: "us-central1", ID: "r1", Fields: map[string]json.RawMessage{"run": json.RawMessage(`{}`)},
				})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.CloudDeploy.DeleteTarget(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			idsdriver.OperationService, "endpoints/r1", "ids.v1.Endpoint", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.CloudIDS.CreateEndpoint(ctx, &idsdriver.Config{
					Project: "demo", Location: "us-central1", ID: "r1", Fields: map[string]json.RawMessage{"severity": json.RawMessage(`"HIGH"`)},
				})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.CloudIDS.DeleteEndpoint(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			cmpdriver.OperationService, "environments/r1", "orchestration.airflow.service.v1.Environment", true,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.Composer.CreateEnvironment(ctx, &cmpdriver.CreateEnvironmentConfig{
					Project: "demo", Location: "us-central1", EnvironmentID: "r1",
				})

				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.Composer.DeleteEnvironment(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			dfdriver.OperationService, "instances/r1", "datafusion.v1.Instance", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.DataFusion.CreateInstance(ctx, &dfdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.DataFusion.DeleteInstance(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			dpdriver.OperationService, "lakes/r1", "dataplex.v1.Lake", true,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.Dataplex.CreateLake(ctx, &dpdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.Dataplex.DeleteLake(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			dsdriver.OperationService, "connectionProfiles/r1", "datastream.v1.ConnectionProfile", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.Datastream.CreateConnectionProfile(ctx, &dsdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.Datastream.DeleteConnectionProfile(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
	}
}

// pathPLocationCalls are the calls of the services whose operations the shared
// poller alone answers.
func pathPLocationCalls() []pathPCall {
	return []pathPCall{
		{
			gkbdriver.OperationService, "backupPlans/r1", "gkebackup.v1.BackupPlan", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.GKEBackup.CreateBackupPlan(ctx, &gkbdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.GKEBackup.DeleteBackupPlan(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			ghdriver.OperationService, "memberships/r1", "gkehub.v1.Membership", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.GKEHub.CreateMembership(ctx, &ghdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.GKEHub.DeleteMembership(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			msdriver.OperationService, "services/r1", "metastore.v1.Service", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.Metastore.CreateService(ctx, &msdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.Metastore.DeleteService(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			nccdriver.OperationService, "hubs/r1", "networkconnectivity.v1.Hub", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.NetworkConnectivity.CreateHub(ctx, &nccdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.NetworkConnectivity.DeleteHub(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			pcadriver.OperationService, "caPools/r1", "security.privateca.v1.CaPool", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.PrivateCA.CreateCaPool(ctx, &pcadriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.PrivateCA.DeleteCaPool(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			ssmdriver.OperationService, "instances/r1", "securesourcemanager.v1.Instance", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.SecureSourceManager.CreateInstance(ctx, &ssmdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.SecureSourceManager.DeleteInstance(ctx, "demo", "us-central1", "r1", false)
				return err
			},
		},
		{
			vpcdriver.OperationService, "connectors/r1", "vpcaccess.v1.Connector", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.VPCAccess.CreateConnector(ctx, &vpcdriver.Config{
					Project: "demo", Location: "us-central1", ID: "r1",
					Fields: map[string]json.RawMessage{"network": json.RawMessage(`"default"`), "ipCidrRange": json.RawMessage(`"10.8.0.0/28"`)},
				})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.VPCAccess.DeleteConnector(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			wfdriver.OperationService, "workflows/r1", "workflows.v1.Workflow", false,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.Workflows.CreateWorkflow(ctx, &wfdriver.Config{Project: "demo", Location: "us-central1", ID: "r1"})
				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.Workflows.DeleteWorkflow(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
		{
			mkdriver.OperationService, "clusters/r1", "managedkafka.v1.Cluster", true,
			func(ctx context.Context, p *gcp.Provider) error {
				_, _, err := p.ManagedKafka.CreateCluster(ctx, &mkdriver.Cluster{
					Project: "demo", Location: "us-central1", ID: "r1", VcpuCount: 3, MemoryBytes: 3 << 30,
					Subnets: []string{"projects/demo/regions/us-central1/subnetworks/s"},
				})

				return err
			},
			func(ctx context.Context, p *gcp.Provider) error {
				_, err := p.ManagedKafka.DeleteCluster(ctx, "demo", "us-central1", "r1")
				return err
			},
		},
	}
}
