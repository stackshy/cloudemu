package gcp_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	assetdriver "github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	rundriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	filestoredriver "github.com/stackshy/cloudemu/v2/services/filestore/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	fndriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
	sudriver "github.com/stackshy/cloudemu/v2/services/serviceusage/driver"
)

// TestFactoryBuildsOperations: the factory gives the registry the provider's
// clock, and its records are read through the operations API.
func TestFactoryBuildsOperations(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := gcp.New(config.WithClock(clock))

	const (
		parent = "projects/p/locations/l"
		name   = parent + "/operations/op-1"
	)

	if _, err := p.Operations.Record(opdriver.Start{Name: name, Kind: opdriver.KindLRO, Parent: parent}); err != nil {
		t.Fatal(err)
	}

	op, err := p.Operations.GetOperation(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	if !op.Created.Equal(clock.Now()) {
		t.Errorf("Created = %v, want the provider clock's %v", op.Created, clock.Now())
	}
}

// TestFactoryRecordsMarkedOperations: a marked method called through the
// factory's API leaves its record.
func TestFactoryRecordsMarkedOperations(t *testing.T) {
	const parent = "projects/p/locations/us-central1"

	p := gcp.New(config.WithContainerEngine(nil), config.WithProjectID("p"), config.WithRegion("us-central1"))

	if _, err := p.CloudRun.CreateService(t.Context(), rundriver.ServiceConfig{
		Name: "web", Project: "p", Location: "us-central1", Containers: []rundriver.Container{{Image: "img"}},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.CloudFunctions.CreateGen2Function(t.Context(), parent+"/functions/f", fndriver.Gen2Function{
		BuildConfig: &fndriver.Gen2BuildConfig{
			Runtime: "go126", Source: &fndriver.Gen2Source{RepoSource: &fndriver.Gen2RepoSource{RepoName: "r"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	const network = "projects/p/global/networks/n"
	if _, err := p.ServiceNetworking.Connect(t.Context(), sndriver.ConnectionConfig{
		Service: "servicenetworking.googleapis.com", Network: network,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ServiceUsage.EnableService(t.Context(), "p", "iap.googleapis.com"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.CloudAsset.ExportAssets(t.Context(), &assetdriver.ExportRequest{Parent: "projects/p",
		OutputConfig: &assetdriver.OutputConfig{GCSDestination: &assetdriver.GCSDestination{URI: "gs://b/o"}}}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.AlloyDB.CreateAlloyDBCluster(t.Context(), rdsdriver.AlloyDBClusterConfig{ID: "c"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ArtifactRegistry.CreateRepository(t.Context(), crdriver.RepositoryConfig{Name: "r"}); err != nil {
		t.Fatal(err)
	}

	channel := ebdriver.EventarcRef{Project: "p", Location: "us-central1", Kind: ebdriver.EventarcChannel, ID: "ch"}
	if _, err := p.Eventarc.CreateEventarcResource(t.Context(), channel, map[string]any{}, false); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Memorystore.CreateCache(t.Context(), cachedriver.CacheConfig{Name: "i", Engine: "redis"}); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Filestore.CreateInstance(t.Context(), &filestoredriver.InstanceConfig{
		Name: parent + "/instances/nfs", Tier: filestoredriver.TierBasicHDD,
	}); err != nil {
		t.Fatal(err)
	}

	for service, target := range map[string]string{
		assetdriver.OperationService:      "projects/p",
		sndriver.OperationService:         network,
		sudriver.OperationService:         "projects/p/services/iap.googleapis.com",
		rundriver.OperationService:        parent + "/services/web",
		fndriver.FunctionOperationService: parent + "/functions/f",
		filestoredriver.OperationService:  parent + "/instances/nfs",

		rdsdriver.AlloyDBOperationService:         parent + "/clusters/c",
		crdriver.ArtifactRegistryOperationService: parent + "/repositories/r",
		ebdriver.EventarcOperationService:         channel.Name(),
		cachedriver.RedisOperationService:         parent + "/instances/i",
	} {
		ops, err := p.Operations.ListOperations(t.Context(), "projects/p", opdriver.Filter{Service: service, ParentPrefix: true})
		if err != nil || len(ops) != 1 || ops[0].Target != target || ops[0].Kind != opdriver.KindLRO {
			t.Errorf("%s operations = %+v, %v; want one on %s", service, ops, err, target)
		}
	}
}

// TestComputeInsertOperation: a library insert into the compute, networking or
// load balancing service leaves a compute operation, listed in the scope of the
// resource.
func TestComputeInsertOperation(t *testing.T) {
	const global = "projects/p/global"

	for name, tc := range map[string]struct {
		insert       func(t *testing.T, p *gcp.Provider) error
		parent, path string // path of the target below parent
	}{
		"instance": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				_, err := p.GCE.RunInstances(t.Context(), computedriver.InstanceConfig{
					ImageID: "debian-12", InstanceType: "e2-small", Tags: map[string]string{computedriver.GCPNameTag: "vm"},
				}, 1)

				return err
			},
			parent: "projects/p/zones/us-east1-a", path: "instances/vm",
		},
		"disk": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				_, err := p.GCE.CreateVolume(t.Context(), computedriver.VolumeConfig{
					Size: 10, AvailabilityZone: "us-east1-b", Tags: map[string]string{computedriver.GCPDiskNameTag: "d"},
				})

				return err
			},
			parent: "projects/p/zones/us-east1-b", path: "disks/d",
		},
		"instance template": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				return p.GCE.CreateInstanceTemplateGCP(t.Context(), computedriver.GCPInstanceTemplate{Name: "tpl"})
			},
			parent: global, path: "instanceTemplates/tpl",
		},
		"firewall": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				vpc, err := p.VPC.CreateVPC(t.Context(), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
				if err != nil {
					return err
				}

				_, err = p.VPC.InsertGCPFirewall(t.Context(), &netdriver.GCPFirewallConfig{
					Name: "fw", Network: vpc.ID, Allowed: []netdriver.GCPFirewallRule{{Protocol: "tcp"}},
				})

				return err
			},
			parent: global, path: "firewalls/fw",
		},
		"address": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				return p.VPC.InsertGCPAddress(t.Context(), netdriver.GCPAddress{
					Project: "p", Scope: "us-east1", Name: "ip", Body: []byte(`{"name":"ip"}`),
				})
			},
			parent: "projects/p/regions/us-east1", path: "addresses/ip",
		},
		"backend service": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				_, err := p.LB.CreateTargetGroup(t.Context(), lbdriver.TargetGroupConfig{Name: "bs", Protocol: "HTTP", Port: 80})

				return err
			},
			parent: global, path: "backendServices/bs",
		},
		"forwarding rule": {
			insert: func(t *testing.T, p *gcp.Provider) error {
				t.Helper()

				_, err := p.LB.CreateLoadBalancer(t.Context(), lbdriver.LBConfig{Name: "fr"})

				return err
			},
			parent: global, path: "forwardingRules/fr",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := gcp.New(config.WithProjectID("p"), config.WithRegion("us-east1"))

			if err := tc.insert(t, p); err != nil {
				t.Fatal(err)
			}

			ops, err := p.Operations.ListOperations(t.Context(), tc.parent, opdriver.Filter{Kind: opdriver.KindCompute})
			if err != nil {
				t.Fatal(err)
			}

			if !slices.ContainsFunc(ops, func(op opdriver.Operation) bool {
				return op.Target == tc.parent+"/"+tc.path && op.Type == "insert" && op.Done
			}) {
				t.Errorf("operations of %s = %+v, want an insert of %s", tc.parent, ops, tc.path)
			}
		})
	}
}

// TestGCPOperationCapPerParent: the registry keeps the newest 1,000 operations
// of a parent, so a poll of the one before them is 404.
func TestGCPOperationCapPerParent(t *testing.T) {
	const (
		parent = "projects/p/locations/l"
		limit  = 1000
	)

	clock := config.NewFakeClock(time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC))
	p := gcp.New(config.WithClock(clock), config.WithGCPProjects("p"))
	srv := gcpserver.NewFromProvider(p)

	record := func(parent string, n int) string {
		name := parent + "/operations/op-" + strconv.Itoa(n)
		if _, err := p.Operations.Record(opdriver.Start{Name: name, Kind: opdriver.KindLRO, Parent: parent}); err != nil {
			t.Fatal(err)
		}

		clock.Advance(time.Second)

		return name
	}
	poll := func(name string, want int) {
		t.Helper()

		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/"+name, http.NoBody))

		if w.Code != want {
			t.Errorf("GET %s = %d %s, want %d", name, w.Code, w.Body, want)
		}
	}

	other := record("projects/p/locations/other", 1)

	first := record(parent, 1)
	for n := 2; n <= limit; n++ {
		record(parent, n)
	}

	poll(first, http.StatusOK)

	last := record(parent, limit+1)

	poll(first, http.StatusNotFound)
	poll(parent+"/operations/op-2", http.StatusOK)
	poll(last, http.StatusOK)
	poll(other, http.StatusOK)
}
