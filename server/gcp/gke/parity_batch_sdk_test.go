// Wire tests for the GKE parity batch: name/count validation, the :updateMaster,
// :setAddons and :setLocations verbs, node pool advanced fields, multi-zone
// instance groups, the v1beta1 surface, the legacy zonal API and server config.

package gke_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/container/v1"
	v1beta1 "google.golang.org/api/container/v1beta1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const batchProject = "mock-project"

type batchEnv struct {
	url string
	svc *container.Service
	ctx context.Context
}

func newBatchEnv(t *testing.T) *batchEnv {
	t.Helper()

	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	svc, err := container.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("container.NewService: %v", err)
	}

	return &batchEnv{url: ts.URL, svc: svc, ctx: context.Background()}
}

func (e *batchEnv) create(t *testing.T, loc string, c *container.Cluster) {
	t.Helper()

	if _, err := e.svc.Projects.Locations.Clusters.Create(parent(batchProject, loc),
		&container.CreateClusterRequest{Cluster: c}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("create %s: %v", c.Name, err)
	}
}

func (e *batchEnv) get(t *testing.T, loc, name string) *container.Cluster {
	t.Helper()

	c, err := e.svc.Projects.Locations.Clusters.Get(clusterName(batchProject, loc, name)).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}

	return c
}

func (e *batchEnv) raw(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(e.ctx, method, e.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)

	return resp.StatusCode, out
}

func wantAPIError(t *testing.T, err error, code int, contains string) {
	t.Helper()

	if err == nil {
		t.Fatalf("expected %d error containing %q, got nil", code, contains)
	}

	msg := err.Error()
	if !strings.Contains(msg, contains) || !strings.Contains(msg, "googleapi: Error "+itoa(code)) {
		t.Fatalf("error = %v, want %d containing %q", err, code, contains)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestSDKGKECreateValidation(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"

	for _, name := range []string{"UPPER_bad", "9lives", "trailing-", strings.Repeat("a", 41)} {
		_, err := e.svc.Projects.Locations.Clusters.Create(parent(batchProject, loc),
			&container.CreateClusterRequest{Cluster: &container.Cluster{Name: name}}).Context(e.ctx).Do()
		wantAPIError(t, err, http.StatusBadRequest, "cluster.name")
	}

	// A negative initialNodeCount cannot be expressed by the typed client's
	// omitempty-less int64, but is by the wire.
	status, body := e.raw(t, http.MethodPost, "/v1/projects/"+batchProject+"/locations/"+loc+"/clusters",
		`{"cluster":{"name":"neg","initialNodeCount":-1}}`)
	if status != http.StatusBadRequest || !strings.Contains(errMessage(body), "initial_node_count") {
		t.Fatalf("negative count: %d %v", status, body)
	}

	list, err := e.svc.Projects.Locations.Clusters.List(parent(batchProject, loc)).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(list.Clusters) != 0 {
		t.Fatalf("rejected creates left %d clusters behind", len(list.Clusters))
	}

	e.create(t, loc, &container.Cluster{Name: "good-1", InitialNodeCount: 1})

	_, err = e.svc.Projects.Locations.Clusters.NodePools.Create(clusterName(batchProject, loc, "good-1"),
		&container.CreateNodePoolRequest{NodePool: &container.NodePool{Name: "Bad_Name!"}}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "node_pool.name")

	status, body = e.raw(t, http.MethodPost, "/v1/projects/"+batchProject+"/locations/"+loc+"/clusters/good-1/nodePools",
		`{"nodePool":{"name":"p","initialNodeCount":-3}}`)
	if status != http.StatusBadRequest || !strings.Contains(errMessage(body), "initial_node_count") {
		t.Fatalf("negative pool count: %d %v", status, body)
	}
}

func errMessage(body map[string]any) string {
	m, _ := body["error"].(map[string]any)
	s, _ := m["message"].(string)

	return s
}

func TestSDKGKEIDAndEtag(t *testing.T) {
	e := newBatchEnv(t)
	e.create(t, "us-central1", &container.Cluster{Name: "c1", InitialNodeCount: 1})

	c := e.get(t, "us-central1", "c1")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(c.Id) {
		t.Fatalf("id %q is not 64 hex", c.Id)
	}

	if c.Etag == "" {
		t.Fatal("etag missing")
	}

	if _, err := e.svc.Projects.Locations.Clusters.SetResourceLabels(clusterName(batchProject, "us-central1", "c1"),
		&container.SetLabelsRequest{ResourceLabels: map[string]string{"a": "b"}, LabelFingerprint: c.LabelFingerprint}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("setResourceLabels: %v", err)
	}

	if after := e.get(t, "us-central1", "c1"); after.Etag == "" || after.Etag == c.Etag {
		t.Fatalf("etag did not change: %q -> %q", c.Etag, after.Etag)
	}
}

func TestSDKGKEUpdateMasterSetAddonsSetLocations(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	name := clusterName(batchProject, loc, "c1")
	e.create(t, loc, &container.Cluster{Name: "c1", InitialNodeCount: 1, InitialClusterVersion: "1.28"})

	op, err := e.svc.Projects.Locations.Clusters.UpdateMaster(name,
		&container.UpdateMasterRequest{MasterVersion: "1.29"}).Context(e.ctx).Do()
	if err != nil || op.OperationType != "UPGRADE_MASTER" {
		t.Fatalf("updateMaster: %v %+v", err, op)
	}

	if got := e.get(t, loc, "c1"); got.CurrentMasterVersion != "1.29.0-gke.0" {
		t.Fatalf("master = %q", got.CurrentMasterVersion)
	}

	_, err = e.svc.Projects.Locations.Clusters.UpdateMaster(name,
		&container.UpdateMasterRequest{MasterVersion: "bogus-9"}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "unsupported")

	_, err = e.svc.Projects.Locations.Clusters.UpdateMaster(name,
		&container.UpdateMasterRequest{MasterVersion: "1.28"}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "downgraded")

	_, err = e.svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMasterVersion: "1.28"}}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "downgraded")

	_, err = e.svc.Projects.Locations.Clusters.SetAddons(name, &container.SetAddonsConfigRequest{
		AddonsConfig: &container.AddonsConfig{DnsCacheConfig: &container.DnsCacheConfig{Enabled: true}},
	}).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("setAddons: %v", err)
	}

	got := e.get(t, loc, "c1")
	if got.AddonsConfig == nil || got.AddonsConfig.DnsCacheConfig == nil || !got.AddonsConfig.DnsCacheConfig.Enabled ||
		got.AddonsConfig.HttpLoadBalancing == nil {
		t.Fatalf("addons = %+v", got.AddonsConfig)
	}

	zones := []string{"us-central1-a", "us-central1-f"}
	if _, err = e.svc.Projects.Locations.Clusters.SetLocations(name,
		&container.SetLocationsRequest{Locations: zones}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("setLocations: %v", err)
	}

	got = e.get(t, loc, "c1")
	if strings.Join(got.Locations, ",") != strings.Join(zones, ",") ||
		strings.Join(got.NodePools[0].Locations, ",") != strings.Join(zones, ",") {
		t.Fatalf("locations cluster=%v pool=%v", got.Locations, got.NodePools[0].Locations)
	}

	_, err = e.svc.Projects.Locations.Clusters.SetLocations(name,
		&container.SetLocationsRequest{Locations: []string{"europe-west1-a"}}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "invalid")

	_, err = e.svc.Projects.Locations.Clusters.UpdateMaster(clusterName(batchProject, loc, "ghost"),
		&container.UpdateMasterRequest{MasterVersion: "latest"}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "not found")
}

func TestSDKGKEUpdateDesiredVersionsAndNetworkMaintenance(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	name := clusterName(batchProject, loc, "c1")
	e.create(t, loc, &container.Cluster{Name: "c1", InitialNodeCount: 1})

	_, err := e.svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMasterVersion: "bogus-9"},
	}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "unsupported")

	if _, err = e.svc.Projects.Locations.Clusters.Update(name, &container.UpdateClusterRequest{
		Update: &container.ClusterUpdate{DesiredMasterVersion: "latest"},
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("update latest: %v", err)
	}

	if got := e.get(t, loc, "c1"); got.CurrentMasterVersion != "1.31.1-gke.0" {
		t.Fatalf("latest resolved to %q", got.CurrentMasterVersion)
	}

	if _, err = e.svc.Projects.Locations.Clusters.SetNetworkPolicy(name, &container.SetNetworkPolicyRequest{
		NetworkPolicy: &container.NetworkPolicy{Provider: "CALICO", Enabled: true},
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("setNetworkPolicy: %v", err)
	}

	if _, err = e.svc.Projects.Locations.Clusters.SetMaintenancePolicy(name, &container.SetMaintenancePolicyRequest{
		MaintenancePolicy: &container.MaintenancePolicy{Window: &container.MaintenanceWindow{
			DailyMaintenanceWindow: &container.DailyMaintenanceWindow{StartTime: "03:00"},
		}},
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("setMaintenancePolicy: %v", err)
	}

	got := e.get(t, loc, "c1")
	if got.NetworkPolicy == nil || !got.NetworkPolicy.Enabled || got.NetworkPolicy.Provider != "CALICO" {
		t.Fatalf("networkPolicy = %+v", got.NetworkPolicy)
	}

	mp := got.MaintenancePolicy
	if mp == nil || mp.Window == nil || mp.Window.DailyMaintenanceWindow == nil ||
		mp.Window.DailyMaintenanceWindow.StartTime != "03:00" || mp.ResourceVersion == "" {
		t.Fatalf("maintenancePolicy = %+v", mp)
	}
}

func TestSDKGKENodePoolAdvancedFields(t *testing.T) {
	e := newBatchEnv(t)
	loc := "us-central1"
	e.create(t, loc, &container.Cluster{Name: "c1", InitialNodeCount: 1})

	pool := nodePoolName(batchProject, loc, "c1", "np")
	if _, err := e.svc.Projects.Locations.Clusters.NodePools.Create(clusterName(batchProject, loc, "c1"),
		&container.CreateNodePoolRequest{NodePool: &container.NodePool{
			Name:              "np",
			InitialNodeCount:  1,
			Locations:         []string{"us-central1-b", "us-central1-c"},
			MaxPodsConstraint: &container.MaxPodsConstraint{MaxPodsPerNode: 64},
			UpgradeSettings:   &container.UpgradeSettings{MaxSurge: 2, MaxUnavailable: 1},
			NetworkConfig:     &container.NodeNetworkConfig{PodRange: "pods", CreatePodRange: false},
		}}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("create pool: %v", err)
	}

	np, err := e.svc.Projects.Locations.Clusters.NodePools.Get(pool).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("get pool: %v", err)
	}

	if strings.Join(np.Locations, ",") != "us-central1-b,us-central1-c" || np.MaxPodsConstraint.MaxPodsPerNode != 64 ||
		np.UpgradeSettings.MaxSurge != 2 || np.UpgradeSettings.MaxUnavailable != 1 || np.UpgradeSettings.Strategy != "SURGE" ||
		np.NetworkConfig == nil || np.NetworkConfig.PodRange != "pods" {
		t.Fatalf("pool = %+v", np)
	}

	// A pool with nothing set reports GKE's defaults.
	if _, err = e.svc.Projects.Locations.Clusters.NodePools.Create(clusterName(batchProject, loc, "c1"),
		&container.CreateNodePoolRequest{NodePool: &container.NodePool{Name: "plain", InitialNodeCount: 1}}).
		Context(e.ctx).Do(); err != nil {
		t.Fatalf("create plain: %v", err)
	}

	plain, _ := e.svc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(batchProject, loc, "c1", "plain")).Context(e.ctx).Do()
	if plain.MaxPodsConstraint.MaxPodsPerNode != 110 || plain.UpgradeSettings.MaxSurge != 1 || len(plain.Locations) != 3 {
		t.Fatalf("defaults = %+v", plain)
	}

	_, err = e.svc.Projects.Locations.Clusters.NodePools.Create(clusterName(batchProject, loc, "c1"),
		&container.CreateNodePoolRequest{NodePool: &container.NodePool{
			Name: "bad", UpgradeSettings: &container.UpgradeSettings{Strategy: "SURGE"},
		}}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "upgrade_settings")

	if _, err = e.svc.Projects.Locations.Clusters.NodePools.Update(pool, &container.UpdateNodePoolRequest{
		UpgradeSettings: &container.UpgradeSettings{MaxSurge: 3},
		Locations:       []string{"us-central1-a"},
		ImageType:       "UBUNTU_CONTAINERD",
	}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("update pool: %v", err)
	}

	np, _ = e.svc.Projects.Locations.Clusters.NodePools.Get(pool).Context(e.ctx).Do()
	if np.UpgradeSettings.MaxSurge != 3 || np.Config.ImageType != "UBUNTU_CONTAINERD" || len(np.Locations) != 1 {
		t.Fatalf("after update = %+v", np)
	}
}

// TestSDKGKEMultiZoneInstanceGroups checks a regional pool advertises one MIG
// per zone, each sized to the node count, and that zones leaving drop their MIG.
func TestSDKGKEMultiZoneInstanceGroups(t *testing.T) {
	cloud := cloudemu.NewGCP()
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{GKE: cloud.GKE, Compute: cloud.GCE, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	svc, err := container.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	migs, err := gcpcompute.NewInstanceGroupManagersRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("mig client: %v", err)
	}

	t.Cleanup(func() { _ = migs.Close() })

	loc := "us-central1"
	if _, err = svc.Projects.Locations.Clusters.Create(parent(batchProject, loc), &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "reg", InitialNodeCount: 2},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	pool := nodePoolName(batchProject, loc, "reg", "default-pool")
	np, _ := svc.Projects.Locations.Clusters.NodePools.Get(pool).Context(ctx).Do()

	if len(np.InstanceGroupUrls) != 3 {
		t.Fatalf("instanceGroupUrls = %v, want one per zone", np.InstanceGroupUrls)
	}

	for _, u := range np.InstanceGroupUrls {
		if zone, _ := parseMIGURL(t, u); zone == loc {
			t.Fatalf("MIG url uses the region as zone: %s", u)
		}
	}

	if got := resolveNodeCount(t, ctx, migs, batchProject, np.InstanceGroupUrls); got != 2 {
		t.Fatalf("node_count = %d, want 2", got)
	}

	removed := np.InstanceGroupUrls[2]

	if _, err = svc.Projects.Locations.Clusters.SetLocations(clusterName(batchProject, loc, "reg"),
		&container.SetLocationsRequest{Locations: []string{"us-central1-a", "us-central1-b"}}).Context(ctx).Do(); err != nil {
		t.Fatalf("setLocations: %v", err)
	}

	np, _ = svc.Projects.Locations.Clusters.NodePools.Get(pool).Context(ctx).Do()
	if len(np.InstanceGroupUrls) != 2 {
		t.Fatalf("after setLocations urls=%v", np.InstanceGroupUrls)
	}

	if got := resolveNodeCount(t, ctx, migs, batchProject, np.InstanceGroupUrls); got != 2 {
		t.Fatalf("after setLocations node_count = %d", got)
	}

	zone, name := parseMIGURL(t, removed)
	if _, gerr := migs.Get(ctx, migReq(batchProject, zone, name)); gerr == nil {
		t.Fatal("MIG in the removed zone still exists")
	}

	if _, err = svc.Projects.Locations.Clusters.NodePools.Delete(pool).Context(ctx).Do(); err != nil {
		t.Fatalf("delete pool: %v", err)
	}

	zone, name = parseMIGURL(t, np.InstanceGroupUrls[0])
	if _, gerr := migs.Get(ctx, migReq(batchProject, zone, name)); gerr == nil {
		t.Fatal("MIG survived node pool delete")
	}
}

func TestSDKGKEServerConfigChannels(t *testing.T) {
	e := newBatchEnv(t)

	cfg, err := e.svc.Projects.Locations.GetServerConfig("projects/" + batchProject + "/locations/us-central1").Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("getServerConfig: %v", err)
	}

	got := map[string]*container.ReleaseChannelConfig{}
	for _, c := range cfg.Channels {
		got[c.Channel] = c
	}

	for _, ch := range []string{"RAPID", "REGULAR", "STABLE", "EXTENDED"} {
		c := got[ch]
		if c == nil || c.DefaultVersion == "" || len(c.ValidVersions) == 0 {
			t.Fatalf("channel %s = %+v", ch, c)
		}

		inList := false

		for _, v := range c.ValidVersions {
			inList = inList || v == c.DefaultVersion
		}

		if !inList {
			t.Fatalf("channel %s default %s not in %v", ch, c.DefaultVersion, c.ValidVersions)
		}
	}

	if got["RAPID"].DefaultVersion == got["STABLE"].DefaultVersion {
		t.Fatal("channels share one default version")
	}

	if len(cfg.ValidImageTypes) < 3 {
		t.Fatalf("validImageTypes = %v", cfg.ValidImageTypes)
	}
}

func TestSDKGKEReleaseChannelPicksChannelDefault(t *testing.T) {
	e := newBatchEnv(t)
	cfg, _ := e.svc.Projects.Locations.GetServerConfig("projects/" + batchProject + "/locations/us-central1").Context(e.ctx).Do()

	for _, c := range cfg.Channels {
		name := strings.ToLower(c.Channel)
		e.create(t, "us-central1", &container.Cluster{
			Name: name, InitialNodeCount: 1, ReleaseChannel: &container.ReleaseChannel{Channel: c.Channel},
		})

		if got := e.get(t, "us-central1", name); got.CurrentMasterVersion != c.DefaultVersion {
			t.Fatalf("%s cluster master = %q, want channel default %q", c.Channel, got.CurrentMasterVersion, c.DefaultVersion)
		}
	}
}

func TestSDKGKEBetaSurface(t *testing.T) {
	e := newBatchEnv(t)

	bsvc, err := v1beta1.NewService(e.ctx, option.WithEndpoint(e.url), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("v1beta1 service: %v", err)
	}

	loc := "us-central1"
	op, err := bsvc.Projects.Locations.Clusters.Create(parent(batchProject, loc), &v1beta1.CreateClusterRequest{
		Cluster: &v1beta1.Cluster{Name: "b1", InitialNodeCount: 1,
			ReleaseChannel: &v1beta1.ReleaseChannel{Channel: "STABLE"}},
	}).Context(e.ctx).Do()
	if err != nil {
		t.Fatalf("beta create: %v", err)
	}

	if !strings.Contains(op.TargetLink, "/v1beta1/projects/") {
		t.Fatalf("beta targetLink = %q", op.TargetLink)
	}

	got, err := bsvc.Projects.Locations.Clusters.Get(clusterName(batchProject, loc, "b1")).Context(e.ctx).Do()
	if err != nil || got.CurrentMasterVersion != "1.29.0-gke.0" || !strings.Contains(got.SelfLink, "/v1beta1/") {
		t.Fatalf("beta get: %v %+v", err, got)
	}

	// The same cluster is visible through v1.
	if v1 := e.get(t, loc, "b1"); v1.Name != "b1" {
		t.Fatalf("v1 get = %+v", v1)
	}

	list, err := bsvc.Projects.Locations.Clusters.List(parent(batchProject, loc)).Context(e.ctx).Do()
	if err != nil || len(list.Clusters) != 1 {
		t.Fatalf("beta list: %v %+v", err, list)
	}

	pool, err := bsvc.Projects.Locations.Clusters.NodePools.Get(nodePoolName(batchProject, loc, "b1", "default-pool")).
		Context(e.ctx).Do()
	if err != nil || pool.UpgradeSettings == nil || pool.MaxPodsConstraint == nil {
		t.Fatalf("beta pool: %v %+v", err, pool)
	}

	cfg, err := bsvc.Projects.Locations.GetServerConfig("projects/" + batchProject + "/locations/" + loc).Context(e.ctx).Do()
	if err != nil || len(cfg.Channels) != 4 {
		t.Fatalf("beta serverConfig: %v %+v", err, cfg)
	}

	if _, err = bsvc.Projects.Locations.Clusters.Delete(clusterName(batchProject, loc, "b1")).Context(e.ctx).Do(); err != nil {
		t.Fatalf("beta delete: %v", err)
	}
}

func TestSDKGKELegacyZonalAPI(t *testing.T) {
	e := newBatchEnv(t)
	zone := "us-central1-a"

	op, err := e.svc.Projects.Zones.Clusters.Create(batchProject, zone, &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "z1", InitialNodeCount: 2},
	}).Context(e.ctx).Do()
	if err != nil || op.OperationType != "CREATE_CLUSTER" {
		t.Fatalf("zonal create: %v %+v", err, op)
	}

	got, err := e.svc.Projects.Zones.Clusters.Get(batchProject, zone, "z1").Context(e.ctx).Do()
	if err != nil || got.Name != "z1" || got.Location != zone {
		t.Fatalf("zonal get: %v %+v", err, got)
	}

	// The zonal cluster is the same object the locations API sees.
	if v := e.get(t, zone, "z1"); v.Id != got.Id {
		t.Fatalf("locations get id %q != zonal id %q", v.Id, got.Id)
	}

	list, err := e.svc.Projects.Zones.Clusters.List(batchProject, zone).Context(e.ctx).Do()
	if err != nil || len(list.Clusters) != 1 {
		t.Fatalf("zonal list: %v %+v", err, list)
	}

	all, err := e.svc.Projects.Zones.Clusters.List(batchProject, "-").Context(e.ctx).Do()
	if err != nil || len(all.Clusters) != 1 {
		t.Fatalf("zonal list '-': %v %+v", err, all)
	}

	checkLegacyVerbs(t, e, zone)
	checkLegacyNodePools(t, e, zone)

	cfg, err := e.svc.Projects.Zones.GetServerconfig(batchProject, zone).Context(e.ctx).Do()
	if err != nil || len(cfg.Channels) != 4 {
		t.Fatalf("zonal serverconfig: %v %+v", err, cfg)
	}

	opGot, err := e.svc.Projects.Zones.Operations.Get(batchProject, zone, op.Name).Context(e.ctx).Do()
	if err != nil || opGot.Name != op.Name {
		t.Fatalf("zonal operation get: %v %+v", err, opGot)
	}

	ops, err := e.svc.Projects.Zones.Operations.List(batchProject, zone).Context(e.ctx).Do()
	if err != nil || len(ops.Operations) == 0 {
		t.Fatalf("zonal operations list: %v %+v", err, ops)
	}

	_, err = e.svc.Projects.Zones.Clusters.Get(batchProject, zone, "ghost").Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusNotFound, "not found")

	if _, err = e.svc.Projects.Zones.Clusters.Delete(batchProject, zone, "z1").Context(e.ctx).Do(); err != nil {
		t.Fatalf("zonal delete: %v", err)
	}

	if _, err = e.svc.Projects.Zones.Clusters.Get(batchProject, zone, "z1").Context(e.ctx).Do(); err == nil {
		t.Fatal("cluster still present after zonal delete")
	}
}

func checkLegacyVerbs(t *testing.T, e *batchEnv, zone string) {
	t.Helper()

	cl := e.svc.Projects.Zones.Clusters

	steps := map[string]func() error{
		"update": func() error {
			_, err := cl.Update(batchProject, zone, "z1", &container.UpdateClusterRequest{
				Update: &container.ClusterUpdate{DesiredNodeVersion: "1.28"}}).Context(e.ctx).Do()
			return err
		},
		"master": func() error {
			_, err := cl.Master(batchProject, zone, "z1", &container.UpdateMasterRequest{MasterVersion: "1.30"}).Context(e.ctx).Do()
			return err
		},
		"addons": func() error {
			_, err := cl.Addons(batchProject, zone, "z1", &container.SetAddonsConfigRequest{
				AddonsConfig: &container.AddonsConfig{DnsCacheConfig: &container.DnsCacheConfig{Enabled: true}}}).
				Context(e.ctx).Do()
			return err
		},
		"locations": func() error {
			_, err := cl.Locations(batchProject, zone, "z1", &container.SetLocationsRequest{
				Locations: []string{zone}}).Context(e.ctx).Do()
			return err
		},
		"logging": func() error {
			_, err := cl.Logging(batchProject, zone, "z1", &container.SetLoggingServiceRequest{
				LoggingService: "none"}).Context(e.ctx).Do()
			return err
		},
		"monitoring": func() error {
			_, err := cl.Monitoring(batchProject, zone, "z1", &container.SetMonitoringServiceRequest{
				MonitoringService: "none"}).Context(e.ctx).Do()
			return err
		},
		"legacyAbac": func() error {
			_, err := cl.LegacyAbac(batchProject, zone, "z1", &container.SetLegacyAbacRequest{Enabled: true}).Context(e.ctx).Do()
			return err
		},
		"resourceLabels": func() error {
			_, err := cl.ResourceLabels(batchProject, zone, "z1", &container.SetLabelsRequest{
				ResourceLabels: map[string]string{"k": "v"}, LabelFingerprint: e.get(t, zone, "z1").LabelFingerprint}).Context(e.ctx).Do()
			return err
		},
		"setNetworkPolicy": func() error {
			_, err := cl.SetNetworkPolicy(batchProject, zone, "z1", &container.SetNetworkPolicyRequest{
				NetworkPolicy: &container.NetworkPolicy{Enabled: true, Provider: "CALICO"}}).Context(e.ctx).Do()
			return err
		},
		"startIpRotation": func() error {
			_, err := cl.StartIpRotation(batchProject, zone, "z1", &container.StartIPRotationRequest{}).Context(e.ctx).Do()
			return err
		},
		"completeIpRotation": func() error {
			_, err := cl.CompleteIpRotation(batchProject, zone, "z1", &container.CompleteIPRotationRequest{}).Context(e.ctx).Do()
			return err
		},
	}

	for name, fn := range steps {
		if err := fn(); err != nil {
			t.Fatalf("legacy %s: %v", name, err)
		}
	}

	got, _ := cl.Get(batchProject, zone, "z1").Context(e.ctx).Do()
	if got.CurrentMasterVersion != "1.30.0-gke.0" || got.CurrentNodeVersion != "1.28.0-gke.0" || got.ResourceLabels["k"] != "v" || got.LoggingService != "none" ||
		got.AddonsConfig.DnsCacheConfig == nil || !got.LegacyAbac.Enabled || got.NetworkPolicy == nil {
		t.Fatalf("legacy verbs did not land: %+v", got)
	}
}

func checkLegacyNodePools(t *testing.T, e *batchEnv, zone string) {
	t.Helper()

	np := e.svc.Projects.Zones.Clusters.NodePools

	if _, err := np.Create(batchProject, zone, "z1", &container.CreateNodePoolRequest{
		NodePool: &container.NodePool{Name: "extra", InitialNodeCount: 1}}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("legacy pool create: %v", err)
	}

	steps := map[string]func() error{
		"setSize": func() error {
			_, err := np.SetSize(batchProject, zone, "z1", "extra", &container.SetNodePoolSizeRequest{NodeCount: 4}).Context(e.ctx).Do()
			return err
		},
		"autoscaling": func() error {
			_, err := np.Autoscaling(batchProject, zone, "z1", "extra", &container.SetNodePoolAutoscalingRequest{
				Autoscaling: &container.NodePoolAutoscaling{Enabled: true, MinNodeCount: 1, MaxNodeCount: 5}}).Context(e.ctx).Do()
			return err
		},
		"setManagement": func() error {
			_, err := np.SetManagement(batchProject, zone, "z1", "extra", &container.SetNodePoolManagementRequest{
				Management: &container.NodeManagement{AutoRepair: true}}).Context(e.ctx).Do()
			return err
		},
		"update": func() error {
			_, err := np.Update(batchProject, zone, "z1", "extra", &container.UpdateNodePoolRequest{
				NodeVersion: "1.29"}).Context(e.ctx).Do()
			return err
		},
		"rollback": func() error {
			_, err := np.Rollback(batchProject, zone, "z1", "extra", &container.RollbackNodePoolUpgradeRequest{}).Context(e.ctx).Do()
			return err
		},
	}

	for name, fn := range steps {
		if err := fn(); err != nil {
			t.Fatalf("legacy pool %s: %v", name, err)
		}
	}

	got, err := np.Get(batchProject, zone, "z1", "extra").Context(e.ctx).Do()
	if err != nil || got.InitialNodeCount != 4 || !got.Autoscaling.Enabled || got.Version != "1.29.0-gke.0" || got.Management.AutoUpgrade {
		t.Fatalf("legacy pool state: %v %+v", err, got)
	}

	pools, err := np.List(batchProject, zone, "z1").Context(e.ctx).Do()
	if err != nil || len(pools.NodePools) != 2 {
		t.Fatalf("legacy pool list: %v %+v", err, pools)
	}

	if _, err = np.Delete(batchProject, zone, "z1", "extra").Context(e.ctx).Do(); err != nil {
		t.Fatalf("legacy pool delete: %v", err)
	}
}

func TestGKEMethodNotAllowedEnvelope(t *testing.T) {
	e := newBatchEnv(t)
	e.create(t, "us-central1", &container.Cluster{Name: "c1", InitialNodeCount: 1})

	status, body := e.raw(t, http.MethodDelete, "/v1/projects/"+batchProject+"/locations/us-central1/serverConfig", "")
	errObj, _ := body["error"].(map[string]any)

	if status != http.StatusMethodNotAllowed || errObj["status"] != "UNIMPLEMENTED" {
		t.Fatalf("405 envelope = %d %v", status, body)
	}

	status, body = e.raw(t, http.MethodPost, "/v1/projects/"+batchProject+"/zones/us-central1-a/serverconfig", "{}")
	errObj, _ = body["error"].(map[string]any)

	if status != http.StatusMethodNotAllowed || errObj["status"] != "UNIMPLEMENTED" {
		t.Fatalf("zonal 405 envelope = %d %v", status, body)
	}
}

func TestGKELegacyPathRejectsUnknownVerb(t *testing.T) {
	e := newBatchEnv(t)

	status, _ := e.raw(t, http.MethodPost, "/v1/projects/"+batchProject+"/zones/us-central1-a/clusters/c1/bogusVerb", "{}")
	if status == http.StatusOK {
		t.Fatalf("unknown legacy verb answered %d", status)
	}
}

func migReq(project, zone, name string) *computepb.GetInstanceGroupManagerRequest {
	return &computepb.GetInstanceGroupManagerRequest{Project: project, Zone: zone, InstanceGroupManager: name}
}

func TestSDKGKECreateRejectsVersionOutsideChannel(t *testing.T) {
	e := newBatchEnv(t)

	_, err := e.svc.Projects.Locations.Clusters.Create(parent(batchProject, "us-central1"), &container.CreateClusterRequest{
		Cluster: &container.Cluster{
			Name: "ch", InitialNodeCount: 1, InitialClusterVersion: "1.31",
			ReleaseChannel: &container.ReleaseChannel{Channel: "STABLE"},
		},
	}).Context(e.ctx).Do()
	wantAPIError(t, err, http.StatusBadRequest, "release channel")

	e.create(t, "us-central1", &container.Cluster{
		Name: "ok", InitialNodeCount: 1, InitialClusterVersion: "latest",
		ReleaseChannel: &container.ReleaseChannel{Channel: "STABLE"},
		NodePools:      []*container.NodePool{{Name: "np", InitialNodeCount: 1, Version: "latest"}},
	})

	got := e.get(t, "us-central1", "ok")
	if got.CurrentMasterVersion != "1.30.0-gke.0" || got.NodePools[0].Version != "1.30.0-gke.0" {
		t.Fatalf("master=%q pool=%q", got.CurrentMasterVersion, got.NodePools[0].Version)
	}
}

func TestSDKGKENodePoolMutationMovesClusterEtag(t *testing.T) {
	e := newBatchEnv(t)
	e.create(t, "us-central1", &container.Cluster{Name: "c1", InitialNodeCount: 1})

	before := e.get(t, "us-central1", "c1").Etag
	if _, err := e.svc.Projects.Locations.Clusters.NodePools.SetSize(nodePoolName(batchProject, "us-central1", "c1", "default-pool"),
		&container.SetNodePoolSizeRequest{NodeCount: 2}).Context(e.ctx).Do(); err != nil {
		t.Fatalf("setSize: %v", err)
	}

	if after := e.get(t, "us-central1", "c1").Etag; after == before {
		t.Fatal("cluster etag unchanged after node pool resize")
	}
}
