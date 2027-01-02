package librarytest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	armdeploydriver "github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	assetdriver "github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	rundriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	filestoredriver "github.com/stackshy/cloudemu/v2/services/filestore/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// libraryOperation is one row of TestLibraryOperationsMatchServe.
type libraryOperation struct {
	name string
	// start makes a long-running call through the Go library and returns the
	// wire server of the same provider and the URL a client polls.
	start func(t *testing.T) (srv http.Handler, poll string)
	// want is part of the poll's answer.
	want string
}

// TestLibraryOperationsMatchServe: a long-running call made through the
// library leaves the operation a wire client polls, as the same call over the
// wire does. Every service whose operations are records has a row.
func TestLibraryOperationsMatchServe(t *testing.T) {
	const gcpOp = "projects/p/locations/l/operations/op-1"

	for _, tc := range []libraryOperation{
		{
			name: "gcp-registry",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.Operations.Record(opdriver.Start{Name: gcpOp, Kind: opdriver.KindLRO, Parent: "projects/p/locations/l"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + gcpOp
			},
			want: `"done":true,"name":"` + gcpOp + `"`,
		},
		{
			name: "run",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"), config.WithContainerEngine(nil))
				if _, err := p.CloudRun.CreateService(t.Context(), rundriver.ServiceConfig{
					Name: "web", Project: "p", Location: "l", Containers: []rundriver.Container{{Image: "img"}},
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v2/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/services/web"`,
		},
		{
			name: "functions-gen1",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.CloudFunctions.CreateFunction(t.Context(), serverlessdriver.FunctionConfig{Name: "f", Runtime: "go126"}); err != nil {
					t.Fatal(err)
				}

				if err := p.CloudFunctions.PutGen1Metadata(t.Context(), "projects/p/locations/us-central1/functions/f", serverlessdriver.Gen1Metadata{
					Description: "from the library",
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"description":"from the library"`,
		},
		{
			name: "functions-gen2",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.CloudFunctions.CreateGen2Function(t.Context(), "projects/p/locations/us-central1/functions/f", serverlessdriver.Gen2Function{
					BuildConfig: &serverlessdriver.Gen2BuildConfig{
						Runtime: "go126", Source: &serverlessdriver.Gen2Source{RepoSource: &serverlessdriver.Gen2RepoSource{RepoName: "r"}},
					},
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v2/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/us-central1/functions/f"`,
		},
		{
			name: "filestore",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.Filestore.CreateInstance(t.Context(), &filestoredriver.InstanceConfig{
					Name: "projects/p/locations/l/instances/nfs", Tier: filestoredriver.TierBasicHDD,
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/instances/nfs"`,
		},
		{
			name: "oci-vcn",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewOCI()

				vcn, err := p.VCN.CreateVPC(t.Context(), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
				if err != nil {
					t.Fatal(err)
				}

				if err := p.VCN.AddVCNCIDR(t.Context(), vcn.ID, "10.1.0.0/16"); err != nil {
					t.Fatal(err)
				}

				ops, err := p.Operations.ListOperations(t.Context(), config.DefaultTenancyOCID, opdriver.Filter{})
				if err != nil || len(ops) != 1 {
					t.Fatalf("operations = %+v, %v; want one", ops, err)
				}

				return ociserver.New(ociserver.DriversFrom(p)), "/20160918/workRequests/" + ops[0].Name
			},
			want: `"operationType":"ADD_VCN_CIDR","status":"SUCCEEDED"`,
		},
		{
			name: "servicenetworking",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.ServiceNetworking.Connect(t.Context(), sndriver.ConnectionConfig{
					Service: "servicenetworking.googleapis.com", Network: "projects/p/global/networks/n",
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"network":"projects/p/global/networks/n"`,
		},
		{
			name: "serviceusage",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.ServiceUsage.EnableService(t.Context(), "p", "iap.googleapis.com"); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"iap.googleapis.com","title":"Cloud Identity-Aware Proxy API"`,
		},
		{
			name: "cloudasset",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if err := p.GCS.CreateBucket(t.Context(), "exported"); err != nil {
					t.Fatal(err)
				}

				if _, err := p.CloudAsset.ExportAssets(t.Context(), &assetdriver.ExportRequest{Parent: "projects/p",
					OutputConfig: &assetdriver.OutputConfig{GCSDestination: &assetdriver.GCSDestination{URI: "gs://b/o"}}}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"id":"exported"`,
		},
		{
			name: "cloudsql",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithProjectID("p"))
				if _, err := p.CloudSQL.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "db1", Engine: "POSTGRES_15"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"operationType":"CREATE","status":"DONE"`,
		},
		{
			name: "compute",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithProjectID("p"))
				if _, err := p.GCE.CreateVolume(t.Context(), computedriver.VolumeConfig{
					Size: 10, AvailabilityZone: "us-east1-b", Tags: map[string]string{computedriver.GCPDiskNameTag: "d1"},
				}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/compute/v1/" + onlyOperation(t, p)
			},
			want: `/compute/v1/projects/p/zones/us-east1-b/disks/d1"`,
		},
		{
			name: "firestore",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				if _, err := p.Firestore.CreateFirestoreDatabase(t.Context(), driver.FirestoreDatabase{Project: "p", DatabaseID: "db-1", LocationID: "nam5"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/databases/db-1"`,
		},
		{
			name: "alloydb",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithProjectID("p"), config.WithRegion("l"))
				if _, err := p.AlloyDB.CreateAlloyDBCluster(t.Context(), rdsdriver.AlloyDBClusterConfig{ID: "c", Location: "l"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/clusters/c"`,
		},
		{
			name: "artifactregistry",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithProjectID("p"), config.WithRegion("l"))
				if _, err := p.ArtifactRegistry.CreateRepository(t.Context(), crdriver.RepositoryConfig{Name: "r"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/repositories/r"`,
		},
		{
			name: "eventarc",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithGCPProjects("p"))
				ref := ebdriver.EventarcRef{Project: "p", Location: "l", Kind: ebdriver.EventarcChannel, ID: "ch"}

				if _, err := p.Eventarc.CreateEventarcResource(t.Context(), ref, map[string]any{}, false); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/channels/ch"`,
		},
		{
			name: "memorystore",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewGCP(config.WithProjectID("p"), config.WithRegion("l"))
				if _, err := p.Memorystore.CreateCache(t.Context(), cachedriver.CacheConfig{Name: "i", Engine: "redis"}); err != nil {
					t.Fatal(err)
				}

				return gcpserver.NewFromProvider(p), "/v1/" + onlyOperation(t, p)
			},
			want: `"name":"projects/p/locations/l/instances/i"`,
		},
		{
			name: "azure-disk",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))
				ctx := scope.WithSubscription(t.Context(), "sub-1")

				if _, err := p.VirtualMachines.CreateVolume(ctx, computedriver.VolumeConfig{Size: 8}); err != nil {
					t.Fatal(err)
				}

				ops, err := p.Operations.ListOperations(ctx, "sub-1", opdriver.Filter{})
				if err != nil || len(ops) != 1 {
					t.Fatalf("operations = %+v, %v; want one", ops, err)
				}

				return azureserver.NewFromProvider(p), sdkconfig.WithAPIVersion(ops[0].ResultPath, "2024-07-01")
			},
			want: `"status":"Succeeded"`,
		},
		{
			name: "azure-what-if",
			start: func(t *testing.T) (http.Handler, string) {
				t.Helper()

				p := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))
				ctx := scope.WithSubscription(t.Context(), "sub-1")

				out, err := p.ARMDeployments.WhatIf(ctx, &armdeploydriver.WhatIfInput{
					Scope: "/subscriptions/sub-1/providers/Microsoft.Resources/deployments/d",
					Planned: []armdeploydriver.PlannedResource{{
						ID: "/subscriptions/sub-1/resourceGroups/rg", ReadErr: cerrors.New(cerrors.NotFound, "not found"),
					}},
				})
				if err != nil || len(out.Properties.Changes) != 1 || out.Properties.Changes[0].ChangeType != "Create" {
					t.Fatalf("WhatIf = %+v, %v; want one Create", out, err)
				}

				ops, err := p.Operations.ListOperations(ctx, "sub-1", opdriver.Filter{})
				if err != nil || len(ops) != 1 {
					t.Fatalf("operations = %+v, %v; want one", ops, err)
				}

				return azureserver.NewFromProvider(p), sdkconfig.WithAPIVersion(ops[0].ResultPath, "2021-04-01")
			},
			want: `"changes":[{"resourceId":"/subscriptions/sub-1/resourceGroups/rg","changeType":"Create",`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, poll := tc.start(t)

			w := httptest.NewRecorder()
			srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, poll, nil))

			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("GET %s = %d %s, want 200 with %s", poll, w.Code, w.Body, tc.want)
			}
		})
	}
}

// onlyOperation is the name of the one operation the calls on p left.
func onlyOperation(t *testing.T, p *gcp.Provider) string {
	t.Helper()

	ops, err := p.Operations.ListOperations(t.Context(), "projects/p", opdriver.Filter{ParentPrefix: true})
	if err != nil || len(ops) != 1 {
		t.Fatalf("operations = %+v, %v; want one", ops, err)
	}

	return ops[0].Name
}
