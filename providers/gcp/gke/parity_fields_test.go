package gke

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

func mustCreate(t *testing.T, m *Mock, in *gkedriver.CreateClusterInput) *gkedriver.Cluster {
	t.Helper()

	c, _, err := m.CreateCluster(context.Background(), in)
	requireNoError(t, err)

	return c
}

func TestCreateClusterRejectsInvalidNamesAndCounts(t *testing.T) {
	neg := int64(-1)

	tests := []struct {
		name  string
		input gkedriver.CreateClusterInput
	}{
		{"uppercase and underscore", gkedriver.CreateClusterInput{Name: "UPPER_bad", Location: "us-central1"}},
		{"leading digit", gkedriver.CreateClusterInput{Name: "1abc", Location: "us-central1"}},
		{"trailing hyphen", gkedriver.CreateClusterInput{Name: "abc-", Location: "us-central1"}},
		{"too long", gkedriver.CreateClusterInput{Name: "a" + strings.Repeat("b", 40), Location: "us-central1"}},
		{"negative initial node count", gkedriver.CreateClusterInput{Name: "ok", Location: "us-central1", InitialNodeCount: &neg}},
		{"bad pool name", gkedriver.CreateClusterInput{
			Name: "ok", Location: "us-central1", NodePools: []gkedriver.NodePoolSpec{{Name: "Bad_Name!"}},
		}},
		{"negative pool count", gkedriver.CreateClusterInput{
			Name: "ok", Location: "us-central1", NodePools: []gkedriver.NodePoolSpec{{Name: "p", InitialNodeCount: &neg}},
		}},
		{"foreign-region location", gkedriver.CreateClusterInput{
			Name: "ok", Location: "us-central1", Locations: []string{"europe-west1-b"},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			_, _, err := m.CreateCluster(context.Background(), &tc.input)
			assertError(t, err, true)

			all, _ := m.ListClusters(context.Background(), "-")
			assertDeep(t, 0, len(all))
		})
	}

	// 40 characters is the limit and a hyphenated name is fine.
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "a" + strings.Repeat("b", 38) + "c", Location: "us-central1"})
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "my-cluster-1", Location: "us-central1"})
}

func TestClusterIDEtagAndLocations(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	c := mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(c.ID) {
		t.Fatalf("id %q is not 64 hex characters", c.ID)
	}

	if c.Etag == "" {
		t.Fatal("etag is empty on create")
	}

	assertDeep(t, []string{"us-central1-a", "us-central1-b", "us-central1-c"}, c.Locations)

	zonal := mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "z1", Location: "us-central1-a"})
	assertDeep(t, []string{"us-central1-a"}, zonal.Locations)

	before := c.Etag
	_, err := m.SetClusterLogging(ctx, "us-central1", "c1", "none")
	requireNoError(t, err)

	got, _ := m.GetCluster(ctx, "us-central1", "c1")
	if got.Etag == before || got.Etag == "" {
		t.Fatalf("etag did not change on update: %q -> %q", before, got.Etag)
	}

	read, _ := m.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, got.Etag, read.Etag)
}

func TestUpdateMasterResolvesAliases(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1", InitialClusterVersion: "1.28"})

	tests := []struct{ in, want string }{
		{"1.29", "1.29.0-gke.0"},
		{"-", gkedriver.StubMasterVer},
		{"1.31.0-gke.0", "1.31.0-gke.0"},
		{"latest", "1.31.1-gke.0"},
	}

	for _, tc := range tests {
		op, err := m.UpdateMaster(ctx, "us-central1", "c1", tc.in)
		requireNoError(t, err)
		assertDeep(t, "UPGRADE_MASTER", op.OperationType)

		got, _ := m.GetCluster(ctx, "us-central1", "c1")
		assertDeep(t, tc.want, got.MasterVersion)
	}

	for _, bad := range []string{"bogus-9", "9.9", ""} {
		_, err := m.UpdateMaster(ctx, "us-central1", "c1", bad)
		assertError(t, err, true)
	}

	_, err := m.UpdateMaster(ctx, "us-central1", "missing", "1.29")
	assertError(t, err, true)
}

func TestUpdateClusterVersionAliases(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	_, err := m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{MasterVersion: "bogus-9"})
	assertError(t, err, true)

	_, err = m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{NodeVersion: "bogus-9"})
	assertError(t, err, true)

	_, err = m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{MasterVersion: "latest"})
	requireNoError(t, err)

	got, _ := m.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, "1.31.1-gke.0", got.MasterVersion)

	// "-" for the nodes means "match the master".
	op, err := m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{NodeVersion: "-"})
	requireNoError(t, err)
	assertDeep(t, "UPGRADE_NODES", op.OperationType)

	pool, _ := m.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	assertDeep(t, "1.31.1-gke.0", pool.Version)
}

func TestSetAddonsMergesAndValidates(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1", Features: &gkedriver.ClusterFeatures{}})

	_, err := m.SetAddons(ctx, "us-central1", "c1", map[string]json.RawMessage{
		"dnsCacheConfig":    json.RawMessage(`{"enabled":true}`),
		"httpLoadBalancing": json.RawMessage(`{"disabled":true}`),
	})
	requireNoError(t, err)

	got, _ := m.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, `{"enabled":true}`, string(got.AddonsConfig["dnsCacheConfig"]))
	assertDeep(t, `{"disabled":true}`, string(got.AddonsConfig["httpLoadBalancing"]))
	assertDeep(t, `{}`, string(got.AddonsConfig["horizontalPodAutoscaling"]))

	_, err = m.SetAddons(ctx, "us-central1", "c1", nil)
	assertError(t, err, true)

	_, err = m.SetAddons(ctx, "us-central1", "nope", map[string]json.RawMessage{"x": json.RawMessage(`{}`)})
	assertError(t, err, true)
}

func TestSetLocationsMovesClusterAndPools(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	zones := []string{"us-central1-a", "us-central1-f"}
	_, err := m.SetLocations(ctx, "us-central1", "c1", zones)
	requireNoError(t, err)

	got, _ := m.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, zones, got.Locations)

	pool, _ := m.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	assertDeep(t, zones, pool.Locations)

	for _, bad := range [][]string{nil, {"europe-west1-b"}, {"us-central1"}, {"us-central1-aa"}} {
		_, err = m.SetLocations(ctx, "us-central1", "c1", bad)
		assertError(t, err, true)
	}

	// desiredLocations on a cluster update does the same.
	_, err = m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{Locations: []string{"us-central1-b"}})
	requireNoError(t, err)

	pool, _ = m.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	assertDeep(t, []string{"us-central1-b"}, pool.Locations)

	_, err = m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{Locations: []string{"asia-east1-a"}})
	assertError(t, err, true)
}

func TestNodePoolCreateKeepsAdvancedFields(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	pods := int64(32)
	np, _, err := m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{
		Name:            "p1",
		Locations:       []string{"us-central1-b", "us-central1-c"},
		MaxPodsPerNode:  &pods,
		UpgradeSettings: &gkedriver.UpgradeSettings{MaxSurge: 2, MaxUnavailable: 1},
		NetworkConfig:   map[string]json.RawMessage{"podRange": json.RawMessage(`"pods"`)},
	})
	requireNoError(t, err)

	got, _ := m.GetNodePool(ctx, "us-central1", "c1", "p1")
	assertDeep(t, []string{"us-central1-b", "us-central1-c"}, got.Locations)
	assertDeep(t, int64(32), got.MaxPodsPerNode)
	assertDeep(t, gkedriver.UpgradeSettings{MaxSurge: 2, MaxUnavailable: 1, Strategy: gkedriver.StrategySurge}, got.UpgradeSettings)
	assertDeep(t, `"pods"`, string(got.NetworkConfig["podRange"]))
	assertDeep(t, got.Locations, np.Locations)

	// A pool that sets none gets GKE's defaults.
	def, _, err := m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{Name: "p2"})
	requireNoError(t, err)
	assertDeep(t, int64(110), def.MaxPodsPerNode)
	assertDeep(t, gkedriver.UpgradeSettings{MaxSurge: 1, Strategy: gkedriver.StrategySurge}, def.UpgradeSettings)
	assertDeep(t, []string{"us-central1-a", "us-central1-b", "us-central1-c"}, def.Locations)
}

func TestNodePoolValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	neg := int64(-2)
	both0 := &gkedriver.UpgradeSettings{Strategy: gkedriver.StrategySurge}

	tests := []struct {
		name string
		spec gkedriver.NodePoolSpec
	}{
		{"bad name", gkedriver.NodePoolSpec{Name: "Bad_Name!"}},
		{"negative count", gkedriver.NodePoolSpec{Name: "p", InitialNodeCount: &neg}},
		{"negative max pods", gkedriver.NodePoolSpec{Name: "p", MaxPodsPerNode: &neg}},
		{"surge both zero", gkedriver.NodePoolSpec{Name: "p", UpgradeSettings: both0}},
		{"negative surge", gkedriver.NodePoolSpec{Name: "p", UpgradeSettings: &gkedriver.UpgradeSettings{MaxSurge: -1}}},
		{"unknown strategy", gkedriver.NodePoolSpec{Name: "p", UpgradeSettings: &gkedriver.UpgradeSettings{Strategy: "NOPE", MaxSurge: 1}}},
		{"foreign location", gkedriver.NodePoolSpec{Name: "p", Locations: []string{"europe-west1-b"}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := m.CreateNodePool(ctx, "us-central1", "c1", &tc.spec)
			assertError(t, err, true)
		})
	}

	_, err := m.SetNodePoolSize(ctx, "us-central1", "c1", "default-pool", -1)
	assertError(t, err, true)

	_, err = m.UpdateNodePool(ctx, "us-central1", "c1", "default-pool", &gkedriver.UpdateNodePoolInput{NodeVersion: "bogus"})
	assertError(t, err, true)

	_, err = m.UpdateNodePool(ctx, "us-central1", "c1", "default-pool", &gkedriver.UpdateNodePoolInput{Locations: []string{"asia-east1-a"}})
	assertError(t, err, true)
}

func TestUpdateNodePoolFields(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	_, err := m.UpdateNodePool(ctx, "us-central1", "c1", "default-pool", &gkedriver.UpdateNodePoolInput{
		ImageType:       "UBUNTU_CONTAINERD",
		Tags:            []string{"web"},
		Locations:       []string{"us-central1-a"},
		UpgradeSettings: &gkedriver.UpgradeSettings{MaxSurge: 3},
	})
	requireNoError(t, err)

	got, _ := m.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	assertDeep(t, "UBUNTU_CONTAINERD", got.ImageType)
	assertDeep(t, []string{"web"}, got.Tags)
	assertDeep(t, []string{"us-central1-a"}, got.Locations)
	assertDeep(t, gkedriver.UpgradeSettings{MaxSurge: 3, Strategy: gkedriver.StrategySurge}, got.UpgradeSettings)
}

func TestNetworkAndMaintenancePolicyEchoed(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	_, err := m.SetMaintenancePolicy(ctx, "us-central1", "c1", json.RawMessage(`[1]`))
	assertError(t, err, true)

	op, err := m.SetNetworkPolicy(ctx, "us-central1", "c1", gkedriver.NetworkPolicy{Provider: "CALICO", Enabled: true})
	requireNoError(t, err)
	assertDeep(t, "SET_NETWORK_POLICY", op.OperationType)

	op, err = m.SetMaintenancePolicy(ctx, "us-central1", "c1", json.RawMessage(`{}`))
	requireNoError(t, err)
	assertDeep(t, "SET_MAINTENANCE_POLICY", op.OperationType)
}

func TestChannelServerConfig(t *testing.T) {
	for _, ch := range []string{gkedriver.ChannelRapid, gkedriver.ChannelRegular, gkedriver.ChannelStable, gkedriver.ChannelExtended} {
		versions := gkedriver.ChannelValidVersions(ch)
		found := false

		for _, v := range versions {
			if v == gkedriver.ChannelDefaultVersion(ch) {
				found = true
			}
		}

		if !found {
			t.Fatalf("channel %s default %q not in its valid versions %v", ch, gkedriver.ChannelDefaultVersion(ch), versions)
		}
	}

	if len(gkedriver.ValidImageTypes()) < 3 {
		t.Fatalf("image types = %v", gkedriver.ValidImageTypes())
	}
}

func TestSnapshotKeepsNewFields(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()
	mustCreate(t, src, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})
	_, err := src.SetLocations(ctx, "us-central1", "c1", []string{"us-central1-a"})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	a, _ := src.GetCluster(ctx, "us-central1", "c1")
	b, _ := dst.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, a.Etag, b.Etag)
	assertDeep(t, a.Locations, b.Locations)

	pa, _ := src.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	pb, _ := dst.GetNodePool(ctx, "us-central1", "c1", "default-pool")
	assertDeep(t, pa.Locations, pb.Locations)
	assertDeep(t, pa.UpgradeSettings, pb.UpgradeSettings)
	assertDeep(t, pa.MaxPodsPerNode, pb.MaxPodsPerNode)
}

func assertDeep(t *testing.T, want, got any) {
	t.Helper()

	if !reflect.DeepEqual(want, got) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestMasterDowngradeRejectedAndDashNeverLowers(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1", InitialClusterVersion: "1.31"})

	for _, v := range []string{"1.29", "1.30.0-gke.0"} {
		_, err := m.UpdateMaster(ctx, "us-central1", "c1", v)
		assertError(t, err, true)

		_, err = m.UpdateCluster(ctx, "us-central1", "c1", &gkedriver.UpdateClusterInput{MasterVersion: v})
		assertError(t, err, true)
	}

	// "-" is the default (1.30), lower than current: the cluster keeps its version.
	_, err := m.UpdateMaster(ctx, "us-central1", "c1", "-")
	requireNoError(t, err)

	got, _ := m.GetCluster(ctx, "us-central1", "c1")
	assertDeep(t, "1.31.1-gke.0", got.MasterVersion)

	// Same version and upgrades are fine.
	_, err = m.UpdateMaster(ctx, "us-central1", "c1", "1.31.1-gke.0")
	requireNoError(t, err)
	_, err = m.UpdateMaster(ctx, "us-central1", "c1", "latest")
	requireNoError(t, err)
}

func TestVersionsResolveWithinChannel(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	ch := func(c string) *gkedriver.ClusterFeatures {
		return &gkedriver.ClusterFeatures{ReleaseChannel: &gkedriver.ReleaseChannel{Channel: c}}
	}

	tests := []struct {
		name, channel, requested, want string
		wantErr                        bool
	}{
		{"latest stable", gkedriver.ChannelStable, "latest", gkedriver.StubMasterVer, false},
		{"alias in channel", gkedriver.ChannelStable, "1.29", gkedriver.ChannelDefaultVersion(gkedriver.ChannelStable), false},
		{"dash is default", gkedriver.ChannelRapid, "-", gkedriver.ChannelDefaultVersion(gkedriver.ChannelRapid), false},
		{"not offered in channel", gkedriver.ChannelStable, "1.31", "", true},
		{"exact patch outside channel", gkedriver.ChannelExtended, "1.31.4-gke.100", "", true},
		{"latest extended", gkedriver.ChannelExtended, "latest", gkedriver.ChannelDefaultVersion(gkedriver.ChannelStable), false},
	}

	for i, tc := range tests {
		c, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
			Name: "c" + string(rune('a'+i)), Location: "us-central1",
			InitialClusterVersion: tc.requested, Features: ch(tc.channel),
		})
		assertError(t, err, tc.wantErr)

		if !tc.wantErr {
			assertDeep(t, tc.want, c.MasterVersion)
		}
	}

	// A channel cluster cannot be moved outside its channel by an update either.
	_, err := m.UpdateMaster(ctx, "us-central1", "ca", "latest")
	requireNoError(t, err)
	_, err = m.UpdateMaster(ctx, "us-central1", "ca", "1.31")
	assertError(t, err, true)
}

func TestEmbeddedAndStandalonePoolVersionsResolve(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{
		Name: "c1", Location: "us-central1", InitialClusterVersion: "1.30",
		NodePools: []gkedriver.NodePoolSpec{{Name: "a", Version: "latest"}, {Name: "b", Version: "-"}, {Name: "c", Version: "1.29"}},
	})

	for name, want := range map[string]string{"a": "1.31.1-gke.0", "b": "1.30.0-gke.0", "c": "1.29.0-gke.0"} {
		np, err := m.GetNodePool(ctx, "us-central1", "c1", name)
		requireNoError(t, err)
		assertDeep(t, want, np.Version)
	}

	_, _, err := m.CreateCluster(ctx, &gkedriver.CreateClusterInput{
		Name: "bad", Location: "us-central1", NodePools: []gkedriver.NodePoolSpec{{Name: "p", Version: "nope"}},
	})
	assertError(t, err, true)

	all, _ := m.ListClusters(ctx, "-")
	assertDeep(t, 1, len(all))

	np, _, err := m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{Name: "d", Version: "-"})
	requireNoError(t, err)
	assertDeep(t, "1.30.0-gke.0", np.Version)

	np, _, err = m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{Name: "e", Version: "latest"})
	requireNoError(t, err)
	assertDeep(t, "1.31.1-gke.0", np.Version)

	_, _, err = m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{Name: "f", Version: "bogus"})
	assertError(t, err, true)
}

func TestNodePoolMutationsBumpClusterEtag(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	mustCreate(t, m, &gkedriver.CreateClusterInput{Name: "c1", Location: "us-central1"})

	etag := func() string {
		c, _ := m.GetCluster(ctx, "us-central1", "c1")
		return c.Etag
	}

	steps := []struct {
		name string
		fn   func() error
	}{
		{"create", func() error {
			_, _, err := m.CreateNodePool(ctx, "us-central1", "c1", &gkedriver.NodePoolSpec{Name: "p"})
			return err
		}},
		{"setSize", func() error { _, err := m.SetNodePoolSize(ctx, "us-central1", "c1", "p", 3); return err }},
		{"autoscaling", func() error {
			_, err := m.SetNodePoolAutoscaling(ctx, "us-central1", "c1", "p", true, 1, 4)
			return err
		}},
		{"management", func() error {
			_, err := m.SetNodePoolManagement(ctx, "us-central1", "c1", "p", false, true)
			return err
		}},
		{"update", func() error {
			_, err := m.UpdateNodePool(ctx, "us-central1", "c1", "p", &gkedriver.UpdateNodePoolInput{ImageType: "UBUNTU_CONTAINERD"})
			return err
		}},
		{"delete", func() error { _, err := m.DeleteNodePool(ctx, "us-central1", "c1", "p"); return err }},
	}

	for _, s := range steps {
		before := etag()
		requireNoError(t, s.fn())

		if etag() == before {
			t.Fatalf("%s did not change the cluster etag", s.name)
		}
	}
}
