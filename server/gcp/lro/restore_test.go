package lro_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	restoreParent = "projects/demo/locations/us-central1"
	createdAt     = "2026-01-02T03:04:05Z"
)

// messageWant is one call and the messages its operation reports.
type messageWant struct {
	name string
	call func(ctx context.Context, p *gcp.Provider) error
	// target and message are the name and the type of the response. An empty
	// message is a delete that answers google.protobuf.Empty.
	target, message string
}

// checkOperationsAfterRestore runs the calls through the library and polls
// each operation, with a longrunning client, on a server that has only the
// restored records.
func checkOperationsAfterRestore(t *testing.T, service, metadataType string, calls []messageWant) {
	t.Helper()

	at, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		t.Fatal(err)
	}

	src := gcp.New(config.WithGCPProjects("demo"), config.WithClock(config.NewFakeClock(at)), config.WithProjectID("demo"), config.WithRegion("us-central1"))
	names := make([]string, len(calls))

	for i, c := range calls {
		if err := c.call(t.Context(), src); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		ops, err := src.Operations.ListOperations(t.Context(), restoreParent, opdriver.Filter{Service: service})
		if err != nil || len(ops) != i+1 {
			t.Fatalf("%s: operations = %+v, %v; want %d", c.name, ops, err, i+1)
		}

		names[i] = ops[i].Name
	}

	poll := restoredOperations(t, src)

	for i, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			op, err := poll.Get(names[i]).Context(t.Context()).Do()
			if err != nil || !op.Done || op.Error != nil {
				t.Fatalf("GetOperation = %+v, %v; want it done", op, err)
			}

			checkMessages(t, op, metadataType, c)
		})
	}
}

func checkMessages(t *testing.T, op *redis.Operation, metadataType string, want messageWant) {
	t.Helper()

	var response, metadata struct {
		Type       string `json:"@type"`
		Name       string `json:"name"`
		Target     string `json:"target"`
		CreateTime string `json:"createTime"`
	}

	if err := json.Unmarshal(op.Response, &response); err != nil {
		t.Fatalf("response %s: %v", op.Response, err)
	}

	if err := json.Unmarshal(op.Metadata, &metadata); err != nil {
		t.Fatalf("metadata %s: %v", op.Metadata, err)
	}

	if want.message == "" {
		if response.Type != "type.googleapis.com/google.protobuf.Empty" {
			t.Errorf("response = %s, want Empty", op.Response)
		}
	} else if response.Type != want.message || response.Name != want.target {
		t.Errorf("response = %s, want a %s named %s", op.Response, want.message, want.target)
	}

	if metadata.Type != metadataType {
		t.Errorf("metadata = %s, want a %s", op.Metadata, metadataType)
	}

	// Artifact Registry's OperationMetadata has no fields.
	if strings.Contains(metadataType, "artifactregistry") {
		return
	}

	if metadata.Target != want.target || !strings.HasPrefix(metadata.CreateTime, strings.TrimSuffix(createdAt, "Z")) {
		t.Errorf("metadata = %s, want target %s at the provider's time %s", op.Metadata, want.target, createdAt)
	}
}

// restoredProvider is a provider that got only the operation records of src.
func restoredProvider(t *testing.T, src *gcp.Provider) *gcp.Provider {
	t.Helper()

	seg, err := snapshottest.Take(t.Context(), src.Operations, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := gcp.New(config.WithGCPProjects("demo"))
	if err := dst.Operations.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	return dst
}

// restoredOperations is the operations client of a server whose provider got
// only the operation records of src.
func restoredOperations(t *testing.T, src *gcp.Provider) *redis.ProjectsLocationsOperationsService {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(restoredProvider(t, src)))
	t.Cleanup(ts.Close)

	svc, err := redis.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc.Projects.Locations.Operations
}

func TestAlloyDBOperationAfterRestore(t *testing.T) {
	const (
		types    = "type.googleapis.com/google.cloud.alloydb.v1."
		cluster  = restoreParent + "/clusters/c1"
		instance = cluster + "/instances/i1"
		backup   = restoreParent + "/backups/b1"
	)

	checkOperationsAfterRestore(t, rdsdriver.AlloyDBOperationService, types+"OperationMetadata", []messageWant{
		{"cluster", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.AlloyDB.CreateAlloyDBCluster(ctx, rdsdriver.AlloyDBClusterConfig{ID: "c1", Location: "us-central1"})
			return err
		}, cluster, types + "Cluster"},
		{"instance", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.AlloyDB.CreateAlloyDBInstance(ctx, rdsdriver.AlloyDBInstanceConfig{
				ClusterID: "c1", ID: "i1", InstanceType: "PRIMARY", CPUCount: 2,
			})

			return err
		}, instance, types + "Instance"},
		{"backup", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.AlloyDB.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{ID: "b1", ClusterID: "c1"})
			return err
		}, backup, types + "Backup"},
		{"delete", func(ctx context.Context, p *gcp.Provider) error {
			return p.AlloyDB.DeleteClusterSnapshot(ctx, "b1")
		}, backup, ""},
	})
}

func TestArtifactRegistryOperationAfterRestore(t *testing.T) {
	const types = "type.googleapis.com/google.devtools.artifactregistry.v1."

	checkOperationsAfterRestore(t, crdriver.ArtifactRegistryOperationService, types+"OperationMetadata", []messageWant{
		{"create", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.ArtifactRegistry.CreateRepository(ctx, crdriver.RepositoryConfig{Name: "r1"})
			return err
		}, restoreParent + "/repositories/r1", types + "Repository"},
		{"delete", func(ctx context.Context, p *gcp.Provider) error {
			return p.ArtifactRegistry.DeleteRepository(ctx, "r1", true)
		}, restoreParent + "/repositories/r1", ""},
	})
}

func TestEventarcOperationAfterRestore(t *testing.T) {
	const (
		types   = "type.googleapis.com/google.cloud.eventarc.v1."
		trigger = restoreParent + "/triggers/t1"
		channel = restoreParent + "/channels/ch1"
	)

	triggerRef := ebdriver.EventarcRef{Project: "demo", Location: "us-central1", Kind: ebdriver.EventarcTrigger, ID: "t1"}
	channelRef := ebdriver.EventarcRef{Project: "demo", Location: "us-central1", Kind: ebdriver.EventarcChannel, ID: "ch1"}

	checkOperationsAfterRestore(t, ebdriver.EventarcOperationService, types+"OperationMetadata", []messageWant{
		{"trigger", func(ctx context.Context, p *gcp.Provider) error {
			if _, err := p.Eventarc.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "bus"}); err != nil {
				return err
			}

			_, err := p.Eventarc.PutEventarcTrigger(ctx, ebdriver.EventarcTriggerWrite{
				Ref: triggerRef, Verb: "create", Rule: ebdriver.Rule{
					Name: "t1", EventBus: "bus", EventPattern: `{"type":["x"]}`, State: "ENABLED",
					Targets: []ebdriver.Target{{ID: "t1", ARN: "run"}},
				},
			})

			return err
		}, trigger, types + "Trigger"},
		{"channel", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.Eventarc.CreateEventarcResource(ctx, channelRef, map[string]any{}, false)
			return err
		}, channel, types + "Channel"},
		{"delete trigger", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.Eventarc.DeleteEventarcTrigger(ctx, ebdriver.EventarcTriggerDelete{Ref: triggerRef, EventBus: "bus"})
			return err
		}, trigger, types + "Trigger"},
	})
}

func TestMemorystoreOperationAfterRestore(t *testing.T) {
	const (
		types    = "type.googleapis.com/google.cloud.redis.v1."
		instance = restoreParent + "/instances/cache"
	)

	checkOperationsAfterRestore(t, cachedriver.RedisOperationService, types+"OperationMetadata", []messageWant{
		{"create", func(ctx context.Context, p *gcp.Provider) error {
			_, err := p.Memorystore.CreateCache(ctx, cachedriver.CacheConfig{Name: "cache", Engine: "redis", NodeType: "BASIC"})
			return err
		}, instance, types + "Instance"},
		{"delete", func(ctx context.Context, p *gcp.Provider) error {
			return p.Memorystore.DeleteCache(ctx, "cache")
		}, instance, ""},
	})
}
