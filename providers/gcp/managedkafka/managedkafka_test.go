package managedkafka

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
)

const (
	proj   = "p"
	region = "us-central1"
	subnet = "projects/p/regions/us-central1/subnetworks/s"
	kmsKey = "projects/p/locations/us-central1/keyRings/r/cryptoKeys/k"
)

func newMock(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithProjectID(proj), config.WithClock(clock)), operations.New(clock, operations.Limits{})), clock
}

func cluster(id string) *mkdriver.Cluster {
	return &mkdriver.Cluster{
		Project: proj, Location: region, ID: id,
		VcpuCount: 3, MemoryBytes: 3 * gib, Subnets: []string{subnet},
		KmsKey: kmsKey, Labels: map[string]string{"a": "b"},
	}
}

func mustCreate(t *testing.T, m *Mock, id string) {
	t.Helper()

	if _, _, err := m.CreateCluster(context.Background(), cluster(id)); err != nil {
		t.Fatalf("CreateCluster(%s): %v", id, err)
	}
}

func TestClusterCRUDAndClone(t *testing.T) {
	m, clock := newMock(t)
	ctx := context.Background()

	c, op, err := m.CreateCluster(ctx, cluster("c1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if c.State != stateActive || !op.Done || op.Type != opCreate || c.CreateTime != clock.Now() {
		t.Fatalf("created = %+v op = %+v", c, op)
	}

	// Mutating a returned value must not alias the store.
	c.Labels["a"] = "mutated"
	c.Subnets[0] = "x"

	got, err := m.GetCluster(ctx, proj, region, "c1")
	if err != nil || got.Labels["a"] != "b" || got.Subnets[0] != subnet {
		t.Fatalf("store aliased: %+v %v", got, err)
	}

	if _, _, err = m.CreateCluster(ctx, cluster("c1")); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate: %v", err)
	}

	if list, _ := m.ListClusters(ctx, proj, region); len(list) != 1 {
		t.Fatalf("list = %d", len(list))
	}

	if _, err = m.DeleteCluster(ctx, proj, region, "c1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err = m.GetCluster(ctx, proj, region, "c1"); !cerrors.IsNotFound(err) {
		t.Fatalf("get after delete: %v", err)
	}
}

func TestClusterValidation(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	cases := map[string]func(c *mkdriver.Cluster){
		"vcpu 2":           func(c *mkdriver.Cluster) { c.VcpuCount = 2; c.MemoryBytes = 2 * gib },
		"mem under":        func(c *mkdriver.Cluster) { c.MemoryBytes = 3*gib - 1 },
		"mem over":         func(c *mkdriver.Cluster) { c.MemoryBytes = 24*gib + 1 },
		"vcpu overflow":    func(c *mkdriver.Cluster) { c.VcpuCount = 1 << 62 },
		"no subnets":       func(c *mkdriver.Cluster) { c.Subnets = nil },
		"11 subnets":       func(c *mkdriver.Cluster) { c.Subnets = make([]string, maxNetworkConfigs+1) },
		"bad subnet shape": func(c *mkdriver.Cluster) { c.Subnets = []string{"projects/p/zones/z/subnetworks/s"} },
		"bad id":           func(c *mkdriver.Cluster) { c.ID = "9starts-with-digit" },
		"empty id":         func(c *mkdriver.Cluster) { c.ID = "" },
		"bad mode":         func(c *mkdriver.Cluster) { c.RebalanceMode = "REBALANCE_SOMETIMES" },
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := cluster("v")
			mutate(c)

			if _, _, err := m.CreateCluster(ctx, c); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("want INVALID_ARGUMENT, got %v", err)
			}
		})
	}
}

func TestClusterMask(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	mustCreate(t, m, "c1")

	desired := &mkdriver.Cluster{
		Project: proj, Location: region, ID: "c1",
		VcpuCount: 4, MemoryBytes: 32 * gib, Subnets: []string{subnet, subnet + "2"},
		RebalanceMode: rebalanceNone, Labels: map[string]string{"x": "y"},
	}

	got, op, err := m.UpdateCluster(ctx, desired, []string{"capacity_config", "gcp_config.access_config.network_configs"})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if op.Type != opUpdate || got.VcpuCount != 4 || got.MemoryBytes != 32*gib || len(got.Subnets) != 2 ||
		got.RebalanceMode != "" || got.Labels["a"] != "b" || got.KmsKey != kmsKey {
		t.Fatalf("masked update = %+v", got)
	}

	desired.KmsKey = kmsKey

	all, _, err := m.UpdateCluster(ctx, desired, []string{"*"})
	if err != nil || all.RebalanceMode != rebalanceNone || all.Labels["x"] != "y" {
		t.Fatalf("* update = %+v %v", all, err)
	}

	for _, bad := range [][]string{nil, {"nope"}, {"state"}, {"gcpConfig.kmsKey"}} {
		if _, _, err := m.UpdateCluster(ctx, desired, bad); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("mask %v: want INVALID_ARGUMENT, got %v", bad, err)
		}
	}

	desired.KmsKey = "other"
	if _, _, err := m.UpdateCluster(ctx, desired, []string{"gcpConfig"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("kmsKey change via gcpConfig: %v", err)
	}

	if _, _, err := m.UpdateCluster(ctx, &mkdriver.Cluster{Project: proj, Location: region, ID: "ghost"},
		[]string{"labels"}); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing: %v", err)
	}
}

func TestTopicsAndCascade(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	topic := func(id string, parts int32) *mkdriver.Topic {
		return &mkdriver.Topic{
			Project: proj, Location: region, ClusterID: "c1", ID: id,
			PartitionCount: parts, ReplicationFactor: 3, Configs: map[string]string{"cleanup.policy": "compact"},
		}
	}

	if _, err := m.CreateTopic(ctx, topic("t1", 1)); !cerrors.IsNotFound(err) {
		t.Fatalf("topic under missing cluster: %v", err)
	}

	mustCreate(t, m, "c1")

	if _, err := m.CreateTopic(ctx, topic("t1", 1)); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	for _, id := range []string{"", "bad/id", ".."} {
		if _, err := m.CreateTopic(ctx, topic(id, 1)); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("topic id %q: %v", id, err)
		}
	}

	if _, err := m.UpdateTopic(ctx, topic("t1", 4), []string{"partition_count"}); err != nil {
		t.Fatalf("grow: %v", err)
	}

	if _, err := m.UpdateTopic(ctx, topic("t1", 2), []string{"partitionCount"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("shrink: %v", err)
	}

	rf := topic("t1", 4)
	rf.ReplicationFactor = 1

	if _, err := m.UpdateTopic(ctx, rf, []string{"*"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("replicationFactor change via *: %v", err)
	}

	if _, err := m.DeleteCluster(ctx, proj, region, "c1"); err != nil {
		t.Fatalf("delete cluster: %v", err)
	}

	if m.topics.Len() != 0 {
		t.Fatalf("topics survived cluster delete: %d", m.topics.Len())
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	mustCreate(t, m, "c1")

	if _, err := m.CreateTopic(ctx, &mkdriver.Topic{
		Project: proj, Location: region, ClusterID: "c1", ID: "t", PartitionCount: 1, ReplicationFactor: 1,
	}); err != nil {
		t.Fatalf("topic: %v", err)
	}

	snap, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	restored, _ := newMock(t)
	if err := restored.Restore(ctx, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if _, err := restored.GetTopic(ctx, proj, region, "c1", "t"); err != nil {
		t.Fatalf("topic after restore: %v", err)
	}
}

// TestMaskMapKeys: a mask path naming one key of a map field (the forms gcloud
// and other clients send) changes that entry only, and removes it when the
// request does not carry it.
func TestMaskMapKeys(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	mustCreate(t, m, "c1")

	topic := func(configs map[string]string) *mkdriver.Topic {
		return &mkdriver.Topic{
			Project: proj, Location: region, ClusterID: "c1", ID: "t1",
			PartitionCount: 3, ReplicationFactor: 3, Configs: configs,
		}
	}

	if _, err := m.CreateTopic(ctx, topic(map[string]string{"cleanup.policy": "compact"})); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	for i, path := range []string{`configs["retention.ms"]`, "configs.retention.ms", "configs.`retention.ms`"} {
		want := map[string]string{"cleanup.policy": "compact", "retention.ms": strconv.Itoa(i)}
		body := topic(map[string]string{"retention.ms": strconv.Itoa(i), "cleanup.policy": "ignored"})

		got, err := m.UpdateTopic(ctx, body, []string{path})
		if err != nil || !maps.Equal(got.Configs, want) {
			t.Fatalf("mask %s: configs = %v, %v; want %v", path, got, err, want)
		}
	}

	got, err := m.UpdateTopic(ctx, topic(nil), []string{`configs["retention.ms"]`})
	if err != nil || !maps.Equal(got.Configs, map[string]string{"cleanup.policy": "compact"}) {
		t.Fatalf("remove one entry: %v, %v", got, err)
	}

	// A key keeps its underscores: only field names have a snake_case form.
	labels := &mkdriver.Cluster{Project: proj, Location: region, ID: "c1", Labels: map[string]string{"cost_center": "x"}}

	c, _, err := m.UpdateCluster(ctx, labels, []string{"labels.cost_center"})
	if err != nil || !maps.Equal(c.Labels, map[string]string{"a": "b", "cost_center": "x"}) {
		t.Fatalf("label entry: %+v, %v", c, err)
	}

	for _, bad := range []string{"configs.", `configs[""]`, `configs["x`, "configsX", "configs.``"} {
		if _, err := m.UpdateTopic(ctx, topic(nil), []string{bad}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("mask %s: want INVALID_ARGUMENT, got %v", bad, err)
		}
	}
}

// TestClusterKeyVersionLabelRules covers the kmsKey, kafkaVersion and labels
// rules, on create and (for the mutable fields) on update.
func TestClusterKeyVersionLabelRules(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	long := strings.Repeat("a", 64)
	many := map[string]string{}

	for i := range 65 {
		many["k"+strconv.Itoa(i)] = "v"
	}

	for name, mutate := range map[string]func(c *mkdriver.Cluster){
		"kms not a name":      func(c *mkdriver.Cluster) { c.KmsKey = "not-a-valid-kms-key" },
		"kms key version":     func(c *mkdriver.Cluster) { c.KmsKey = kmsKey + "/cryptoKeyVersions/1" },
		"kms bad key id":      func(c *mkdriver.Cluster) { c.KmsKey = kmsKey + "!" },
		"kms bad ring id":     func(c *mkdriver.Cluster) { c.KmsKey = strings.Replace(kmsKey, "/cryptoKeys/", "!/cryptoKeys/", 1) },
		"kms other region":    func(c *mkdriver.Cluster) { c.KmsKey = strings.Replace(kmsKey, region, "europe-west1", 1) },
		"version":             func(c *mkdriver.Cluster) { c.KafkaVersion = "not-a-real-version" },
		"version patch":       func(c *mkdriver.Cluster) { c.KafkaVersion = "3.7.1" },
		"version 4.3.x":       func(c *mkdriver.Cluster) { c.KafkaVersion = "4.3.x" },
		"label key uppercase": func(c *mkdriver.Cluster) { c.Labels = map[string]string{"BAD_KEY": "v"} },
		"label key digit":     func(c *mkdriver.Cluster) { c.Labels = map[string]string{"1digit": "v"} },
		"label key long":      func(c *mkdriver.Cluster) { c.Labels = map[string]string{long: "v"} },
		"label value long":    func(c *mkdriver.Cluster) { c.Labels = map[string]string{"k": long} },
		"label value upper":   func(c *mkdriver.Cluster) { c.Labels = map[string]string{"k": "Prod"} },
		"65 labels":           func(c *mkdriver.Cluster) { c.Labels = many },
	} {
		t.Run(name, func(t *testing.T) {
			c := cluster("bad")
			mutate(c)

			if _, _, err := m.CreateCluster(ctx, c); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("want INVALID_ARGUMENT, got %v", err)
			}
		})
	}

	ok := cluster("ok")
	ok.KmsKey = strings.Replace(kmsKey, "projects/p/", "projects/example.com:keys/", 1)
	ok.KafkaVersion = "3.7.x"
	ok.Labels = map[string]string{"env": "", "cost_center-1": "42", long[:63]: long[:63]}

	if _, _, err := m.CreateCluster(ctx, ok); err != nil {
		t.Fatalf("valid cluster: %v", err)
	}

	bad := cluster("ok")
	bad.KafkaVersion = "9.9.x"
	bad.Labels = map[string]string{"BAD_KEY": "v"}

	for _, path := range []string{"kafkaVersion", "labels", "labels.BAD_KEY"} {
		if _, _, err := m.UpdateCluster(ctx, bad, []string{path}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("update %s: want INVALID_ARGUMENT, got %v", path, err)
		}
	}
}

// TestTopicReplicationWithinBrokers: replicationFactor cannot exceed the
// cluster's brokers, max(3, ceil(vCPUs / 15)), and a downscale removes none.
func TestTopicReplicationWithinBrokers(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	mustCreate(t, m, "small")

	big := cluster("big")
	big.VcpuCount, big.MemoryBytes = 46, 46*gib

	if _, _, err := m.CreateCluster(ctx, big); err != nil {
		t.Fatalf("create big: %v", err)
	}

	// Its 4 brokers need 4 vCPUs.
	big.VcpuCount, big.MemoryBytes = 3, 3*gib

	if _, _, err := m.UpdateCluster(ctx, big, []string{"capacityConfig"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("downscale below the brokers: want INVALID_ARGUMENT, got %v", err)
	}

	if got, err := m.GetCluster(ctx, proj, region, "big"); err != nil || got.VcpuCount != 46 {
		t.Fatalf("refused downscale changed the cluster: %+v %v", got, err)
	}

	big.VcpuCount, big.MemoryBytes = 4, 4*gib

	if _, _, err := m.UpdateCluster(ctx, big, []string{"capacityConfig"}); err != nil {
		t.Fatalf("downscale big: %v", err)
	}

	create := func(clusterID, id string, factor int32) error {
		_, err := m.CreateTopic(ctx, &mkdriver.Topic{
			Project: proj, Location: region, ClusterID: clusterID, ID: id, PartitionCount: 1, ReplicationFactor: factor,
		})

		return err
	}

	for _, tc := range []struct {
		cluster string
		brokers int32
	}{{"small", 3}, {"big", 4}} {
		if err := create(tc.cluster, "fits", tc.brokers); err != nil {
			t.Fatalf("%s: factor %d: %v", tc.cluster, tc.brokers, err)
		}

		if err := create(tc.cluster, "over", tc.brokers+1); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s: factor %d: want INVALID_ARGUMENT, got %v", tc.cluster, tc.brokers+1, err)
		}
	}

	// An upscale adds brokers.
	big.VcpuCount, big.MemoryBytes = 75, 75*gib

	if _, _, err := m.UpdateCluster(ctx, big, []string{"capacityConfig"}); err != nil {
		t.Fatalf("upscale big: %v", err)
	}

	if err := create("big", "after-upscale", 5); err != nil {
		t.Fatalf("factor 5 on 5 brokers: %v", err)
	}
}

// TestClusterUpscaleBrokerDropLimit covers Google's 10% limit on per-broker
// vCPU and memory drops during a cluster upscale, and the override flag.
func TestClusterUpscaleBrokerDropLimit(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	c := cluster("scale")
	c.VcpuCount, c.MemoryBytes = 45, 90*gib

	if _, _, err := m.CreateCluster(ctx, c); err != nil {
		t.Fatalf("create: %v", err)
	}

	// 45 -> 48 vCPUs adds a 4th broker: avg vCPU drops 15 -> 12 (20%) and avg
	// memory drops 30 -> 12 (60%).
	up := cluster("scale")
	up.VcpuCount, up.MemoryBytes = 48, 48*gib

	if _, _, err := m.UpdateCluster(ctx, up, []string{"capacityConfig"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("45->48 without override: want INVALID_ARGUMENT, got %v", err)
	}

	if got, err := m.GetCluster(ctx, proj, region, "scale"); err != nil || got.VcpuCount != 45 || got.BrokerCount != 3 {
		t.Fatalf("refused upscale changed cluster: %+v %v", got, err)
	}

	// 45 -> 54 vCPUs keeps avg vCPU at 13.5 (exact 10% drop), but holding
	// memory at 90 GiB drops avg memory from 30 to 22.5 GiB (25%).
	memDrop := cluster("scale")
	memDrop.VcpuCount, memDrop.MemoryBytes = 54, 90*gib

	if _, _, err := m.UpdateCluster(ctx, memDrop, []string{"capacityConfig"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("memory drop >10%% without override: want INVALID_ARGUMENT, got %v", err)
	}

	// At 54 vCPUs / 108 GiB both averages drop exactly 10% (15->13.5, 30->27).
	edge := cluster("scale")
	edge.VcpuCount, edge.MemoryBytes = 54, 108*gib

	if _, _, err := m.UpdateCluster(ctx, edge, []string{"capacityConfig"}); err != nil {
		t.Fatalf("exact 10%% drop should succeed: %v", err)
	}

	// Reset to a fresh cluster to test the override flag on 45 -> 48.
	o := cluster("override")
	o.VcpuCount, o.MemoryBytes = 45, 45*gib

	if _, _, err := m.CreateCluster(ctx, o); err != nil {
		t.Fatalf("create override: %v", err)
	}

	oUp := cluster("override")
	oUp.VcpuCount, oUp.MemoryBytes = 48, 48*gib
	oUp.AllowBrokerDownscaleOnClusterUpscale = true

	got, _, err := m.UpdateCluster(ctx, oUp, []string{"capacityConfig", "updateOptions.allowBrokerDownscaleOnClusterUpscale"})
	if err != nil || got.VcpuCount != 48 || got.BrokerCount != 4 {
		t.Fatalf("45->48 with override: %+v %v", got, err)
	}
}

// TestTopicConfigNames: only Kafka topic properties are accepted, on create
// and on update.
func TestTopicConfigNames(t *testing.T) {
	m, _ := newMock(t)
	ctx := context.Background()

	mustCreate(t, m, "c1")

	topic := func(configs map[string]string) *mkdriver.Topic {
		return &mkdriver.Topic{
			Project: proj, Location: region, ClusterID: "c1", ID: "t1",
			PartitionCount: 1, ReplicationFactor: 1, Configs: configs,
		}
	}

	bogus := topic(map[string]string{"bogus.config": "xyz"})

	if _, err := m.CreateTopic(ctx, bogus); !cerrors.IsInvalidArgument(err) || !strings.Contains(err.Error(), "bogus.config") {
		t.Fatalf("create: want INVALID_ARGUMENT naming bogus.config, got %v", err)
	}

	if _, err := m.CreateTopic(ctx, topic(map[string]string{"min.insync.replicas": "1", "flush.ms": "10"})); err != nil {
		t.Fatalf("valid configs: %v", err)
	}

	for _, path := range []string{"configs", "configs.bogus.config", "*"} {
		if _, err := m.UpdateTopic(ctx, bogus, []string{path}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("update %s: want INVALID_ARGUMENT, got %v", path, err)
		}
	}

	for _, bad := range [][2]string{
		{"retention.ms", "banana"},
		{"min.insync.replicas", "-4"},
		{"cleanup.policy", "drop"},
		{"compression.type", "rar"},
		{"min.cleanable.dirty.ratio", "1.5"},
		{"preallocate", "yes"},
		{"message.timestamp.type", "Other"},
		{"flush.messages", "0"},
		{"index.interval.bytes", "2147483648"},
		{"max.message.bytes", "2147483648"},
		{"min.insync.replicas", "2147483648"},
		{"segment.bytes", "2147483648"},
		{"segment.index.bytes", "2147483648"},
		{"leader.replication.throttled.replicas", "banana"},
		{"follower.replication.throttled.replicas", "0:1,2"},
		{"message.format.version", "banana"},
		{"compression.type", "ZSTD"},
		{"message.timestamp.type", "createtime"},
	} {
		name, val := bad[0], bad[1]
		bad := topic(map[string]string{name: val})
		if _, err := m.CreateTopic(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("create %s=%q: want INVALID_ARGUMENT, got %v", name, val, err)
		}

		if _, err := m.UpdateTopic(ctx, bad, []string{"configs." + name}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("update %s=%q: want INVALID_ARGUMENT, got %v", name, val, err)
		}
	}

	// Valid boundary values pass.
	valid := topic(map[string]string{
		"retention.ms": "-1", "cleanup.policy": "compact,delete",
		"min.cleanable.dirty.ratio": "0.5", "preallocate": "true",
		"message.timestamp.type": "CreateTime", "compression.type": "zstd",
		"flush.messages": "1", "segment.bytes": "2147483647",
		"leader.replication.throttled.replicas": "*", "follower.replication.throttled.replicas": "0:1, 1:2",
		"message.format.version": "3.0-IV1",
	})
	valid.ID = "t2"

	if _, err := m.CreateTopic(ctx, valid); err != nil {
		t.Fatalf("valid boundary configs: %v", err)
	}

	// Kafka trims a value and reads a boolean ignoring case; the value is
	// stored as sent.
	lenient := map[string]string{
		"unclean.leader.election.enable": "False", "preallocate": "TRUE",
		"retention.ms": " 2000 ", "compression.type": "zstd ",
		"min.cleanable.dirty.ratio": "\t0.5\n",
	}
	loose := topic(lenient)
	loose.ID = "t3"

	got, err := m.CreateTopic(ctx, loose)
	if err != nil {
		t.Fatalf("create with lenient values: %v", err)
	}

	if !maps.Equal(got.Configs, lenient) {
		t.Fatalf("create: configs = %q, want them as sent", got.Configs)
	}

	for name, val := range lenient {
		if got, err = m.UpdateTopic(ctx, loose, []string{"configs." + name}); err != nil {
			t.Fatalf("update %s=%q: %v", name, val, err)
		}

		if got.Configs[name] != val {
			t.Fatalf("update %s = %q, want %q", name, got.Configs[name], val)
		}
	}
}
