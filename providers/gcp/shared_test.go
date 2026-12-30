package gcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	idsdriver "github.com/stackshy/cloudemu/v2/services/cloudids/driver"
	rundriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	msdriver "github.com/stackshy/cloudemu/v2/services/metastore/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/securesourcemanager/driver"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// probeFault fails every driver call once armed.
type probeFault struct{ armed bool }

func (f *probeFault) Intercept(ctx context.Context, _ *config.Call, next func(context.Context) error) error {
	if f.armed {
		return errors.New("injected")
	}

	return next(ctx)
}

const (
	probeProject = "p"
	probeRegion  = "us-central1"
)

// TestRouteProbes checks that the probes the server routes shared paths with
// see exactly the stored resources, in their own scope, and answer while every
// driver call fails.
func TestRouteProbes(t *testing.T) {
	fault := &probeFault{}
	p := gcp.New(config.WithProjectID(probeProject), config.WithInterceptors(fault))

	before := probeAnswers(p, probeProject, probeRegion, "r1")
	for name, got := range before {
		if got {
			t.Errorf("%s = true before anything exists", name)
		}
	}

	seedProbed(t, p)

	fault.armed = true

	for name, got := range probeAnswers(p, probeProject, probeRegion, "r1") {
		if !got {
			t.Errorf("%s = false for the stored resource", name)
		}
	}

	// AlloyDB keys a cluster by its id alone, and a GKE name is asked in every
	// location.
	for name, got := range probeAnswers(p, probeProject, "europe-west1", "r1") {
		want := name == "alloydb.OwnsCluster" || name == "alloydb.HasClusters" ||
			name == "gke.HasClusterNamed" || name == "spanner.OwnsInstance" || name == "spanner.HasInstances"
		if got != want {
			t.Errorf("%s in another location = %v, want %v", name, got, want)
		}
	}
}

// probeAnswers asks every probe about id in one scope.
func probeAnswers(p *gcp.Provider, project, location, id string) map[string]bool {
	return map[string]bool{
		"alloydb.OwnsCluster":                 p.AlloyDB.OwnsCluster(id),
		"alloydb.HasClusters":                 p.AlloyDB.HasClusters(),
		"cloudids.OwnsEndpoint":               p.CloudIDS.OwnsEndpoint(project, location, id),
		"cloudids.HasEndpoints":               p.CloudIDS.HasEndpoints(project, location),
		"cloudrun.OwnsJob":                    p.CloudRun.OwnsJob(project, location, id),
		"cloudrun.OwnsService":                p.CloudRun.OwnsService(project, location, id),
		"dataform.OwnsRepository":             p.Dataform.OwnsRepository(project, location, id),
		"dataform.HasRepositories":            p.Dataform.HasRepositories(project, location),
		"gke.OwnsCluster":                     p.GKE.OwnsCluster(location, id),
		"gke.HasClusters":                     p.GKE.HasClusters(location),
		"gke.HasClusterNamed":                 p.GKE.HasClusterNamed(id),
		"managedkafka.OwnsCluster":            p.ManagedKafka.OwnsCluster(project, location, id),
		"managedkafka.HasClusters":            p.ManagedKafka.HasClusters(project, location),
		"metastore.OwnsService":               p.Metastore.OwnsService(project, location, id),
		"securesourcemanager.OwnsInstance":    p.SecureSourceManager.OwnsInstance(project, location, id),
		"securesourcemanager.HasInstances":    p.SecureSourceManager.HasInstances(project, location),
		"securesourcemanager.OwnsRepository":  p.SecureSourceManager.OwnsRepository(project, location, id),
		"securesourcemanager.HasRepositories": p.SecureSourceManager.HasRepositories(project, location),
		"spanner.OwnsInstance":                p.Spanner.OwnsInstance("projects/" + project + "/instances/" + id),
		"spanner.HasInstances":                p.Spanner.HasInstances(project),
	}
}

// seedProbed creates one resource named r1 for each probe.
func seedProbed(t *testing.T, p *gcp.Provider) {
	t.Helper()

	ctx := context.Background()
	image := []rundriver.Container{{Image: "gcr.io/p/web:v1"}}
	instance := json.RawMessage(`"projects/p/locations/us-central1/instances/r1"`)

	_, alloyErr := p.AlloyDB.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "r1"})
	_, _, idsErr := p.CloudIDS.CreateEndpoint(ctx, &idsdriver.Config{
		Project: probeProject, Location: probeRegion, ID: "r1", Fields: map[string]json.RawMessage{"severity": json.RawMessage(`"HIGH"`)},
	})
	_, jobErr := p.CloudRun.CreateJob(ctx, rundriver.JobConfig{
		Name: "r1", Project: probeProject, Location: probeRegion, Containers: image,
	})
	_, serviceErr := p.CloudRun.CreateService(ctx, rundriver.ServiceConfig{
		Name: "r1", Project: probeProject, Location: probeRegion, Containers: image,
	})
	_, dataformErr := p.Dataform.CreateRepository(ctx, &dfdriver.RepositoryConfig{
		Project: probeProject, Location: probeRegion, ID: "r1",
	})
	_, _, gkeErr := p.GKE.CreateCluster(ctx, &gkedriver.CreateClusterInput{Name: "r1", Location: probeRegion})
	_, _, kafkaErr := p.ManagedKafka.CreateCluster(ctx, &mkdriver.Cluster{
		Project: probeProject, Location: probeRegion, ID: "r1", VcpuCount: 3, MemoryBytes: 3 << 30,
		Subnets: []string{"projects/p/regions/us-central1/subnetworks/s"},
	})
	_, _, metastoreErr := p.Metastore.CreateService(ctx, &msdriver.Config{Project: probeProject, Location: probeRegion, ID: "r1"})
	_, _, instanceErr := p.SecureSourceManager.CreateInstance(ctx, &ssmdriver.Config{
		Project: probeProject, Location: probeRegion, ID: "r1",
	})
	_, _, repositoryErr := p.SecureSourceManager.CreateRepository(ctx, &ssmdriver.Config{
		Project: probeProject, Location: probeRegion, ID: "r1", Fields: map[string]json.RawMessage{"instance": instance},
	})
	_, _, spannerErr := p.Spanner.CreateInstance(ctx, spdriver.CreateInstanceConfig{
		Name: "projects/p/instances/r1", Config: "projects/p/instanceConfigs/regional-us-central1", DisplayName: "r1-name", NodeCount: 1,
	})

	if err := errors.Join(alloyErr, idsErr, jobErr, serviceErr, dataformErr, gkeErr, kafkaErr, metastoreErr,
		instanceErr, repositoryErr, spannerErr); err != nil {
		t.Fatal(err)
	}
}
