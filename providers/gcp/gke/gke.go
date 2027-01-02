// Package gke provides an in-memory mock of GCP Kubernetes Engine (GKE).
//
// It covers the GKE control-plane (Clusters, NodePools, and the long-running
// Operations they emit) plus a live Kubernetes data plane. When a shared
// kubernetes.APIServer is wired in, GetCluster's Endpoint + masterAuth CA point
// at a real in-memory apiserver so `gcloud container clusters get-credentials`
// yields a working kubeconfig. Without one, GetCluster reports a deterministic
// control-plane IP (matching real GKE's bare-IP `endpoint` field) so kubeconfig
// rendering still works syntactically.
package gke

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Cluster and node pool status values (real GKE clusterStatus / nodePoolStatus
// enums). PROVISIONING_ERROR, ERROR, and DEGRADED are not modeled: the mock
// has no failure injection for the control-plane provisioning path.
const (
	statusProvisioning = "PROVISIONING"
	statusRunning      = "RUNNING"
	statusReconciling  = "RECONCILING"
)

// Operation status values (real GKE Operation.status enum). PENDING is not
// modeled: the mock starts every operation directly in RUNNING.
const (
	opStatusRunning  = "RUNNING"
	opStatusDone     = "DONE"
	opStatusAborting = "ABORTING"
)

// opTypeUpgradeNodes is the operation type of a node pool upgrade, the only
// operation GKE can cancel.
const opTypeUpgradeNodes = "UPGRADE_NODES"

// A canceled operation ends DONE with google.rpc code 1.
const (
	canceledCode    = 1
	canceledMessage = "Operation was canceled."
)

// opTypeUpdateCluster is the operation type of every cluster change that is not
// a version upgrade. GKE documents SET_LABELS, SET_MASTER_AUTH, SET_NETWORK_POLICY
// and SET_MAINTENANCE_POLICY as unused in its favor.
const opTypeUpdateCluster = "UPDATE_CLUSTER"

// stubNodeVersion is the version a node pool reports when none was asked for.
const stubNodeVersion = "1.30.0-gke.0"

const (
	cpuMetricRunning   = 0.25
	memMetricRunning   = 1024.0 * 1024.0 * 256.0 // 256 MiB
	defaultNodeCount   = 1
	defaultMachineType = "e2-medium"
	defaultDiskSizeGB  = 100
	// defaultImageType/defaultServiceAccount are the node-config values real GKE
	// fills in when the request omits them. The Terraform google provider marks
	// node_config.image_type and node_config.service_account computed and sources
	// them from the server, so a read that omits them shows a perpetual
	// image_type: "" -> "COS_CONTAINERD" (and service_account) diff that never
	// converges.
	defaultImageType      = "COS_CONTAINERD"
	defaultServiceAccount = "default"

	// defaultServicesCIDR mirrors GKE's default Kubernetes Services IP range.
	defaultServicesCIDR = "34.118.224.0/20"
	// defaultClusterCIDR is the default pod IP range for the cluster.
	defaultClusterCIDR = "10.0.0.0/14"
	// defaultNodeIPv4CIDRSize is the per-node pod CIDR block size (/24).
	defaultNodeIPv4CIDRSize = 24

	// controlPlaneIPFirstOctet anchors synthesized control-plane IPs in a
	// public-looking /8, matching real GKE's public endpoint shape.
	controlPlaneIPFirstOctet = 35
	octetMod                 = 253
	octetShift8              = 8
	octetShift16             = 16
)

// Mock is the in-memory GKE backend.
type Mock struct {
	mu sync.RWMutex

	clusters  *memstore.Store[gkedriver.Cluster]
	nodePools *memstore.Store[gkedriver.NodePool] // keyed by clusterName + "/" + nodePoolName
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	// clusterSettle/nodePoolSettle/opSettle overlay a transient
	// PROVISIONING/RECONCILING/RUNNING window over a cluster's, node pool's, or
	// operation's stored terminal status, so create/mutate calls report the real
	// GKE intermediate state before settling, matching how real Container Engine
	// Operations poll RUNNING before DONE while the target resource is still
	// PROVISIONING/RECONCILING. Each Set is a no-op unless config.Options.
	// AsyncSettle is set (SettleDuration returns 0 -> inactive window -> the
	// historical synchronous behavior). The Sets carry their own locks.
	clusterSettle  *settle.Set
	nodePoolSettle *settle.Set
	opSettle       *settle.Set

	opts       *config.Options
	monitoring mondriver.Monitoring
	// nodeGroups is where a new node pool gets its managed instance groups.
	nodeGroups NodeGroups
	// creates orders the creates of one cluster and of its node pools, which
	// call Compute Engine without mu held.
	creates idempotency.Keys
	// groupSyncs orders, per cluster, the changes that move or remove the
	// instance groups of its pools, which call Compute Engine without mu held.
	groupSyncs idempotency.Keys

	// k8sAPI is the shared in-memory Kubernetes data-plane server. When set,
	// CreateCluster registers a fresh ClusterState with api and Endpoint()
	// returns the URL clients should hit. When nil, Endpoint() returns the
	// Wave 1 sentinel host so existing tests keep working.
	k8sAPI *kubernetes.APIServer
	// k8sUIDs maps "{location}/{name}" → the UID we registered with k8sAPI.
	k8sUIDs map[string]string

	// Node syncs run without mu held and are serialized per cluster, so a large
	// resize does not stall other clusters. nodeMu guards only the syncs map.
	nodeMu sync.Mutex
	syncs  map[string]*clusterSync // keyed like clusters
}

// New creates a new GKE mock. The operations it returns are recorded in ops and
// read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	kubernetes.EnsureClusterCA(opts)

	return &Mock{
		clusters:       memstore.New[gkedriver.Cluster](),
		nodePools:      memstore.New[gkedriver.NodePool](),
		ops:            ops,
		clusterSettle:  settle.NewSet(),
		nodePoolSettle: settle.NewSet(),
		opSettle:       settle.NewSet(),
		opts:           opts,
		k8sUIDs:        make(map[string]string),
		syncs:          make(map[string]*clusterSync),
	}
}

// clusterState overlays a cluster's settle window (if any) onto its stored
// terminal status.
func (m *Mock) clusterState(key, final string) string {
	return m.clusterSettle.State(key, m.opts.Clock.Now(), final)
}

// nodePoolState overlays a node pool's settle window (if any) onto its stored
// terminal status.
func (m *Mock) nodePoolState(key, final string) string {
	return m.nodePoolSettle.State(key, m.opts.Clock.Now(), final)
}

// opState overlays an operation's settle window (if any) onto its stored
// terminal status.
func (m *Mock) opState(name, final string) string {
	return m.opSettle.State(name, m.opts.Clock.Now(), final)
}

// SetMonitoring wires a Cloud Monitoring backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetK8sAPI wires a shared in-memory Kubernetes data-plane server. After
// this is set, CreateCluster registers a fresh ClusterState with api and
// Endpoint() returns the URL of that state for the given cluster. Pass the
// same *kubernetes.APIServer as gcpserver.Drivers.K8sAPI when constructing
// the SDK-compat server, so kubeconfigs land on the right backend.
func (m *Mock) SetK8sAPI(api *kubernetes.APIServer) {
	m.mu.Lock()
	m.k8sAPI = api
	m.mu.Unlock()

	if api != nil {
		// A restored snapshot may hold clusters whose Nodes were never built.
		api.OnRestore(m.resyncAllNodes)
	}
}

// ClusterCA returns the CA a cluster advertises in
// masterAuth.clusterCaCertificate: base64 of the PEM certificate.
//
//cloudemu:nointercept a part of the cluster answer; no Kubernetes Engine operation
func (m *Mock) ClusterCA() string { return m.opts.ClusterCAData() }

// Endpoint returns the data-plane URL clients should target for a given
// cluster. If a Kubernetes APIServer is wired and the cluster has a
// registered UID, returns "<base>/k8s/<uid>", the in-memory data plane. An
// https base drops its scheme ("host:port/k8s/<uid>"): real GKE's endpoint is a
// bare host, and clients build the URL as "https://" + endpoint, which then
// reaches the per-cluster path. An http base (in-process tests) keeps its
// scheme, since prefixing https would not reach it. Otherwise returns the
// cluster's synthesized control-plane IP (a bare IPv4 address, matching real
// GKE's `endpoint` field) so a kubeconfig renders to a well-formed host.
//
//cloudemu:nointercept a part of the cluster answer; no Kubernetes Engine operation
func (m *Mock) Endpoint(location, name string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := clusterKey(location, name)

	if m.k8sAPI != nil {
		if uid, ok := m.k8sUIDs[key]; ok {
			if base := m.k8sAPI.BaseURL(); base != "" {
				return strings.TrimPrefix(base, "https://") + "/k8s/" + uid
			}
		}
	}

	if c, ok := m.clusters.Get(key); ok && c.ControlPlaneIP != "" {
		return c.ControlPlaneIP
	}

	return controlPlaneIP(location, name)
}

// controlPlaneIP synthesizes a deterministic, public-looking IPv4 address for a
// cluster's control-plane endpoint. Real GKE returns such an IP in the Cluster
// `endpoint` field; the emulator has no real control-plane host without a wired
// data plane, so a stable per-cluster IP stands in.
func controlPlaneIP(location, name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(location + "/" + name))
	sum := h.Sum32()

	return fmt.Sprintf("%d.%d.%d.%d",
		controlPlaneIPFirstOctet,
		(sum>>octetShift16)%octetMod+1,
		(sum>>octetShift8)%octetMod+1,
		sum%octetMod+1,
	)
}

// emitClusterMetrics pushes container.googleapis.com metrics for a cluster.
// Real GKE samples per-container/per-node metrics; the mock emits a single
// representative datum per metric per cluster so SDK consumers see traffic.
func (m *Mock) emitClusterMetrics(ctx context.Context, clusterName string) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	dims := map[string]string{
		"project_id":   m.opts.ProjectID,
		"cluster_name": clusterName,
	}

	data := []mondriver.MetricDatum{
		{Namespace: "container.googleapis.com", MetricName: "container/cpu/usage_time",
			Value: cpuMetricRunning, Unit: "s", Dimensions: dims, Timestamp: now},
		{Namespace: "container.googleapis.com", MetricName: "container/memory/used_bytes",
			Value: memMetricRunning, Unit: "By", Dimensions: dims, Timestamp: now},
		{Namespace: "container.googleapis.com", MetricName: "node/count",
			Value: 1, Unit: "1", Dimensions: dims, Timestamp: now},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// operationService is the Service of the operations GKE records. A record's
// parent is the operation's location; GKE operation names carry none.
const (
	operationService = "container"
	operationParents = "locations"
)

func (m *Mock) recordOperation(opType, location, target string) (*gkedriver.Operation, error) {
	return m.recordNamedOperation(idgen.GenerateID("operation-"), opType, location, target)
}

func (m *Mock) recordNamedOperation(name, opType, location, target string) (*gkedriver.Operation, error) {
	rec, err := m.ops.Record(opdriver.Start{
		Name:    name,
		Kind:    opdriver.KindLRO,
		Service: operationService,
		Parent:  operationParents + "/" + location,
		Type:    opType,
		Target:  target,
	})
	if err != nil {
		return nil, err
	}

	return m.toOperation(&rec), nil
}

// toOperation is a record in GKE's shape, with its settle window applied.
func (m *Mock) toOperation(rec *opdriver.Operation) *gkedriver.Operation {
	op := &gkedriver.Operation{
		Name:          rec.Name,
		Location:      strings.TrimPrefix(rec.Parent, operationParents+"/"),
		OperationType: rec.Type,
		Status:        m.opState(rec.Name, opStatusDone),
		TargetLink:    rec.Target,
		StartTime:     rec.Started,
		EndTime:       rec.Ended,
	}

	// The shared record persists cancellation. Only ABORTING is transient,
	// and it expires at the original upgrade deadline.
	if rec.Canceled {
		if op.Status == opStatusRunning {
			op.Status = opStatusAborting
		}

		op.ErrorCode, op.ErrorMessage = canceledCode, canceledMessage
	}

	return op
}

// recordOperationAsync behaves like recordOperation but additionally opens an
// opSettle window so GetOperation/ListOperations report the intermediate
// RUNNING status until dur elapses, mirroring how a real GKE LRO polls RUNNING
// while its target cluster/node pool is still PROVISIONING/RECONCILING. now and
// dur are shared with the caller's resource-level settle.Set.Begin call so both
// windows open and close in lockstep. A non-positive dur (AsyncSettle off)
// leaves the operation observed DONE immediately, unchanged from before. The
// window opens before the record is stored, so no reader sees it DONE first.
func (m *Mock) recordOperationAsync(opType, location, target string, now time.Time, dur time.Duration) (*gkedriver.Operation, error) {
	name := idgen.GenerateID("operation-")
	m.opSettle.Begin(name, opStatusRunning, now, dur)

	op, err := m.recordNamedOperation(name, opType, location, target)
	if err != nil {
		m.opSettle.Clear(name)

		return nil, err
	}

	return op, nil
}

// CreateCluster registers a new cluster and any nested node pools.
func (m *Mock) CreateCluster(ctx context.Context, input *gkedriver.CreateClusterInput) (*gkedriver.Cluster, *gkedriver.Operation, error) {
	if input.Name == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "cluster name is required")
	}

	if input.Location == "" {
		input.Location = m.opts.Region
	}

	if err := validateClusterCreate(input); err != nil {
		return nil, nil, err
	}

	// The bootstrap/explicit node pools provision alongside the cluster in real
	// GKE, so they share the cluster's settle window rather than their own
	// standalone CreateNodePool window.
	now, settleDur := m.opts.Clock.Now().UTC(), m.opts.SettleDuration(settle.DefaultGKEClusterSettle)

	defer m.syncNodes(input.Location, input.Name)

	cluster, err := m.addCluster(ctx, input, now, settleDur)
	if err != nil {
		return nil, nil, err
	}

	op, err := m.recordOperationAsync("CREATE_CLUSTER", input.Location,
		"locations/"+input.Location+"/clusters/"+input.Name, now, settleDur)
	if err != nil {
		return nil, nil, err
	}

	m.emitClusterMetrics(ctx, input.Name)

	return cluster, op, nil
}

// addCluster builds and saves the cluster of input with its node pools. It
// holds the cluster's key, so no other create of it or of a pool in it runs
// while its instance groups are made.
func (m *Mock) addCluster(
	ctx context.Context, input *gkedriver.CreateClusterInput, now time.Time, settleDur time.Duration,
) (*gkedriver.Cluster, error) {
	key := clusterKey(input.Location, input.Name)

	release := m.creates.HoldKeys(ctx, key)
	defer release()

	// Only a create adds a cluster, so the name stays free while the key is held.
	if m.clusters.Has(key) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "cluster %q already exists", input.Name)
	}

	cluster, err := buildCluster(input, key, now)
	if err != nil {
		return nil, err
	}

	// Bootstrap default node pool when none specified. This matches real GKE. The
	// cluster-level nodeConfig (when present) configures that pool; absent
	// fields fall back to defaults via nodePoolFromSpec.
	pools := append([]gkedriver.NodePoolSpec(nil), input.NodePools...)
	if len(pools) == 0 {
		pools = []gkedriver.NodePoolSpec{defaultPoolSpec(input)}
	}

	if err := resolveSpecVersions(pools, &cluster); err != nil {
		return nil, err
	}

	built, err := buildPools(pools, &cluster, scope.ProjectOr(ctx, m.opts.ProjectID), now)
	if err != nil {
		return nil, err
	}

	m.awaitGroupSync(ctx, input.Location, input.Name)

	if _, err := m.createNodeGroups(ctx, built); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.storePoolsLocked(&cluster, built, now, settleDur)

	// Wave 2: if a Kubernetes data-plane server is wired, register a fresh
	// ClusterState and remember the UID so Endpoint() can return a working
	// URL.
	m.registerK8sLocked(key, cluster.Name, cluster.MasterVersion)

	m.clusters.Set(key, cluster)
	m.clusterSettle.Begin(key, statusProvisioning, now, settleDur)

	out := cluster
	out.Status = m.clusterState(key, out.Status)

	return &out, nil
}

// storePoolsLocked saves the new cluster's pools. Caller holds m.mu.
func (m *Mock) storePoolsLocked(cluster *gkedriver.Cluster, pools []gkedriver.NodePool, now time.Time, settleDur time.Duration) {
	for i := range pools {
		np := pools[i]
		npKey := nodePoolKey(cluster.Location, cluster.Name, np.Name)

		// cluster.nodeConfig mirrors the default (first) pool's effective config,
		// frozen at creation: real GKE keeps returning it even after the default
		// pool is deleted (remove_default_node_pool).
		if i == 0 {
			cluster.NodeConfig = gkedriver.NodeConfigSpec{
				MachineType:    np.MachineType,
				DiskSizeGB:     np.DiskSizeGB,
				OauthScopes:    np.OauthScopes,
				ImageType:      np.ImageType,
				Tags:           np.Tags,
				Metadata:       np.Metadata,
				ServiceAccount: np.ServiceAccount,
				Labels:         np.Labels,
				Extra:          np.NodeConfigExtra,
			}
		}

		m.nodePools.Set(npKey, np)
		m.nodePoolSettle.Begin(npKey, statusProvisioning, now, settleDur)

		cluster.NodePoolNames = append(cluster.NodePoolNames, np.Name)
	}
}

// buildPools turns the specs into the new cluster's pools and checks that they
// fit in one cluster.
func buildPools(specs []gkedriver.NodePoolSpec, c *gkedriver.Cluster, project string, now time.Time) ([]gkedriver.NodePool, error) {
	out := make([]gkedriver.NodePool, 0, len(specs))
	for i := range specs {
		np := nodePoolFromSpec(&specs[i], c.Name, c.Location, c.Locations, now)
		np.GroupProject = project
		out = append(out, np)
	}

	return out, checkClusterTotal(c.Autopilot, out)
}

// resolveSpecVersions resolves each node pool spec's version against the new
// cluster: empty means the master version, "-" the same, and "latest" or an alias
// resolves within the cluster's channel.
func resolveSpecVersions(pools []gkedriver.NodePoolSpec, c *gkedriver.Cluster) error {
	channel := ""
	if c.ReleaseChannel != nil {
		channel = c.ReleaseChannel.Channel
	}

	for i := range pools {
		v, err := resolvePoolVersion(pools[i].Version, channel, c.MasterVersion, c.MasterVersion)
		if err != nil {
			return err
		}

		pools[i].Version = v
	}

	return nil
}

// registerK8sLocked registers a data-plane ClusterState for the cluster when a
// Kubernetes server is wired. Caller holds m.mu.
func (m *Mock) registerK8sLocked(key, name, masterVersion string) {
	if m.k8sAPI == nil {
		return
	}

	uid, state := m.k8sAPI.RegisterCluster()
	// GKE clusters take the Google OAuth tokens kubectl gets from
	// gke-gcloud-auth-plugin.
	m.k8sAPI.SetClusterOwner(uid, k8sdriver.DistributionGKE, name)
	// A GKE cluster runs only the workers of its node pools.
	state.UseManagedNodes()

	m.k8sUIDs[key] = uid
	m.syncK8sVersionLocked(key, masterVersion)
}

// buildCluster assembles the stored cluster of a create request: defaults, the
// resolved version and locations, the requested feature blocks, and its first etag.
func buildCluster(input *gkedriver.CreateClusterInput, key string, now time.Time) (gkedriver.Cluster, error) {
	cluster := gkedriver.Cluster{
		Name:              input.Name,
		ID:                newClusterID(key),
		Location:          input.Location,
		Description:       input.Description,
		Network:           defaultIfEmpty(input.Network, "default"),
		Subnetwork:        defaultIfEmpty(input.Subnetwork, "default"),
		InitialNodeCount:  derefInt64(input.InitialNodeCount),
		NodeIPv4CIDRSize:  defaultNodeIPv4CIDRSize,
		ClusterIPv4CIDR:   defaultClusterCIDR,
		ServicesIPv4CIDR:  defaultServicesCIDR,
		ControlPlaneIP:    controlPlaneIP(input.Location, input.Name),
		LoggingService:    defaultIfEmpty(input.LoggingService, "logging.googleapis.com/kubernetes"),
		MonitoringService: defaultIfEmpty(input.MonitoringService, "monitoring.googleapis.com/kubernetes"),
		ResourceLabels:    copyLabels(input.ResourceLabels),
		Status:            statusRunning,
		CreatedAt:         now,
		Locations:         append([]string(nil), input.Locations...),
	}

	channel := ""
	if input.Features != nil && input.Features.ReleaseChannel != nil {
		channel = input.Features.ReleaseChannel.Channel
	}

	version, err := resolveVersion(input.InitialClusterVersion, channel)
	if err != nil {
		return gkedriver.Cluster{}, err
	}

	cluster.MasterVersion = version
	cluster.NodeVersion = version

	if len(cluster.Locations) == 0 {
		cluster.Locations = gkedriver.DefaultLocations(input.Location)
	}

	if err := applyFeatures(&cluster, input.Features); err != nil {
		return gkedriver.Cluster{}, err
	}

	bumpEtag(&cluster)

	return cluster, nil
}

// defaultPoolSpec builds the bootstrap default node pool real GKE materializes
// when a create request specifies no explicit node pools. The cluster-level
// nodeConfig (when present) configures that pool; absent fields fall back to
// defaults via nodePoolFromSpec. The InitialNodeCount pointer is carried through
// untouched so an explicit 0 (autoscale-from-zero) reaches the pool, while a nil
// (absent) count resolves to the GKE default.
func defaultPoolSpec(input *gkedriver.CreateClusterInput) gkedriver.NodePoolSpec {
	spec := gkedriver.NodePoolSpec{
		Name:             "default-pool",
		InitialNodeCount: input.InitialNodeCount,
	}

	if nc := input.NodeConfig; nc != nil {
		spec.MachineType = nc.MachineType
		spec.DiskSizeGB = nc.DiskSizeGB
		spec.OauthScopes = nc.OauthScopes
		spec.ImageType = nc.ImageType
		spec.Tags = nc.Tags
		spec.Metadata = nc.Metadata
		spec.ServiceAccount = nc.ServiceAccount
		spec.Labels = nc.Labels
		spec.NodeConfigExtra = nc.Extra
	}

	return spec
}

func nodePoolFromSpec(
	spec *gkedriver.NodePoolSpec, clusterName, location string, clusterLocations []string, now time.Time,
) gkedriver.NodePool {
	// Honor an explicit count (including 0 for autoscale-from-zero); only
	// backfill the GKE default when the field was genuinely absent (nil).
	count := int64(defaultNodeCount)
	if spec.InitialNodeCount != nil {
		count = *spec.InitialNodeCount
	}

	// GKE defaults auto-upgrade/auto-repair to true; an explicit management
	// block (even one setting them false) must survive the round-trip.
	autoUpgrade, autoRepair := true, true
	if spec.Management != nil {
		autoUpgrade = spec.Management.AutoUpgrade
		autoRepair = spec.Management.AutoRepair
	}

	locations := append([]string(nil), spec.Locations...)
	if len(locations) == 0 {
		locations = append([]string(nil), clusterLocations...)
	}

	return gkedriver.NodePool{
		Locations:       locations,
		MaxPodsPerNode:  maxPodsOrDefault(spec.MaxPodsPerNode),
		UpgradeSettings: upgradeSettingsOrDefault(spec.UpgradeSettings),
		NetworkConfig:   spec.NetworkConfig,
		Name:            spec.Name,
		ClusterName:     clusterName,
		Location:        location,
		NodeCount:       count,
		MachineType:     defaultIfEmpty(spec.MachineType, defaultMachineType),
		DiskSizeGB:      defaultIfZero(spec.DiskSizeGB, defaultDiskSizeGB),
		OauthScopes:     spec.OauthScopes,
		ImageType:       defaultIfEmpty(spec.ImageType, defaultImageType),
		Tags:            spec.Tags,
		Metadata:        spec.Metadata,
		ServiceAccount:  defaultIfEmpty(spec.ServiceAccount, defaultServiceAccount),
		Labels:          spec.Labels,
		NodeConfigExtra: spec.NodeConfigExtra,
		Extra:           spec.Extra,
		Version:         defaultIfEmpty(spec.Version, stubNodeVersion),
		AutoscalingMin:  spec.AutoscalingMin,
		AutoscalingMax:  spec.AutoscalingMax,
		AutoscalingOn:   spec.AutoscalingOn,
		AutoUpgrade:     autoUpgrade,
		AutoRepair:      autoRepair,
		Status:          statusRunning,
		CreatedAt:       now,
	}
}

// GetCluster returns a single cluster by location+name.
func (m *Mock) GetCluster(_ context.Context, location, name string) (*gkedriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := clusterKey(location, name)

	c, ok := m.clusters.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", name, location)
	}

	out := c
	out.LabelFingerprint = labelFingerprint(out.ResourceLabels)
	out.Status = m.clusterState(key, out.Status)

	return &out, nil
}

// ListClusters returns clusters in a location ("-" for all locations).
func (m *Mock) ListClusters(_ context.Context, location string) ([]gkedriver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.clusters.All()
	out := make([]gkedriver.Cluster, 0, len(all))

	//nolint:gocritic // map values are sized for accuracy.
	for k, c := range all {
		if location != "" && location != "-" && c.Location != location {
			continue
		}

		c.LabelFingerprint = labelFingerprint(c.ResourceLabels)
		c.Status = m.clusterState(k, c.Status)
		out = append(out, c)
	}

	// Deterministic order: map iteration is random, but real clients (gcloud
	// container clusters list, SDK pagination, snapshot diffs) expect a stable
	// listing. Sort by name.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// UpdateCluster applies a partial update. A desiredNodeVersion also rolls the
// version of the targeted node pool(s), matching real GKE where a cluster-level
// node-version update propagates to the pools it upgrades.
func (m *Mock) UpdateCluster(
	ctx context.Context, location, name string, req *gkedriver.UpdateClusterInput,
) (*gkedriver.Operation, error) {
	release := m.holdGroupSync(ctx, location, name)
	defer release()

	input := *req

	opType, err := m.prepareClusterUpdate(location, name, &input)
	if err != nil {
		return nil, err
	}

	return m.withGroupsResynced(ctx, location, name, "", movePools(input.Locations), func() (*gkedriver.Operation, error) {
		return m.applyUpdate(location, name, opType, &input)
	})
}

// applyUpdate stores a validated cluster update and records its operation.
func (m *Mock) applyUpdate(location, name, opType string, input *gkedriver.UpdateClusterInput) (*gkedriver.Operation, error) {
	var effectiveNode string

	if uerr := m.updateCluster(location, name, func(c *gkedriver.Cluster) error {
		effectiveNode = m.applyClusterUpdate(c, input, clusterKey(location, name))

		return nil
	}); uerr != nil {
		return nil, uerr
	}

	target := "locations/" + location + "/clusters/" + name

	var (
		op  *gkedriver.Operation
		err error
	)

	if opType == opTypeUpgradeNodes {
		now, settleDur := m.opts.Clock.Now().UTC(), m.opts.SettleDuration(settle.DefaultGKEReconcileSettle)
		m.rollNodePoolVersions(location, name, input.NodePoolID, effectiveNode, now, settleDur)
		op, err = m.recordOperationAsync(opType, location, target, now, settleDur)
	} else {
		op, err = m.recordOperation(opType, location, target)
	}

	if err != nil {
		return nil, err
	}

	if len(input.Locations) > 0 {
		m.setPoolLocations(location, name, input.Locations)
	}

	m.updatePools(location, name, input)

	return op, nil
}

// prepareClusterUpdate validates an update, resolves its version aliases in
// place, and returns the operation type it will record.
func (m *Mock) prepareClusterUpdate(location, name string, input *gkedriver.UpdateClusterInput) (string, error) {
	if input.ReleaseChannel != nil && !validChannel(input.ReleaseChannel.Channel) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "Invalid release channel %q.", input.ReleaseChannel.Channel)
	}

	if err := validateUpdateNetworks(input); err != nil {
		return "", err
	}

	if err := m.checkUpdateLimits(location, name, input); err != nil {
		return "", err
	}

	masterVersion, nodeVersion, err := m.resolveUpdateVersions(location, name, input)
	if err != nil {
		return "", err
	}

	if len(input.Locations) > 0 {
		if lerr := validateLocations(location, input.Locations); lerr != nil {
			return "", lerr
		}
	}

	input.MasterVersion, input.NodeVersion = masterVersion, nodeVersion

	switch {
	case nodeVersion != "":
		return opTypeUpgradeNodes, nil
	case masterVersion != "":
		return "UPGRADE_MASTER", nil
	default:
		return opTypeUpdateCluster, nil
	}
}

// validateUpdateNetworks checks the control plane range and the authorized
// networks an update sets.
func validateUpdateNetworks(input *gkedriver.UpdateClusterInput) error {
	if err := validateControlPlaneAccess(input.MasterAuthorizedNetworksConfig, input.ControlPlaneEndpointsConfig); err != nil {
		return err
	}

	return validateMasterCIDRPatch(input.Patches)
}

// checkUpdateLimits checks the node limits an update's new zones or
// autoscaling maximum could break.
func (m *Mock) checkUpdateLimits(location, name string, input *gkedriver.UpdateClusterInput) error {
	if a := input.Autoscaling; a != nil {
		if err := m.checkAutoscalingLimit(location, name, input.NodePoolID, a.MaxNodeCount); err != nil {
			return err
		}
	}

	if len(input.Locations) == 0 {
		return nil
	}

	return m.checkLocationsLimit(location, name, input.Locations)
}

// resolveUpdateVersions resolves the desired master and node versions of an
// update against the cluster's channel and current master version.
func (m *Mock) resolveUpdateVersions(location, name string, input *gkedriver.UpdateClusterInput) (master, node string, err error) {
	channel, current, err := m.versionContext(location, name)
	if err != nil {
		return "", "", err
	}

	if input.ReleaseChannel != nil {
		channel = input.ReleaseChannel.Channel
	}

	if input.MasterVersion != "" {
		if master, err = resolveMasterTarget(input.MasterVersion, channel, current); err != nil {
			return "", "", err
		}
	}

	node, err = resolveNodeVersion(input.NodeVersion, channel)

	return master, node, err
}

// applyClusterUpdate applies a validated update to c and returns the node
// version the pools must roll to ("" when none).
func (m *Mock) applyClusterUpdate(c *gkedriver.Cluster, input *gkedriver.UpdateClusterInput, key string) string {
	applyClusterBlockUpdates(c, input)

	if input.LoggingService != "" {
		c.LoggingService = input.LoggingService
	}

	if input.MonitoringService != "" {
		c.MonitoringService = input.MonitoringService
	}

	if input.ResourceLabels != nil {
		c.ResourceLabels = copyLabels(input.ResourceLabels)
	}

	if input.MasterVersion != "" {
		c.MasterVersion = input.MasterVersion
		m.syncK8sVersionLocked(key, c.MasterVersion)
	}

	node := input.NodeVersion
	if node == "-" {
		node = masterOrStub(c.MasterVersion)
	}

	if node != "" {
		c.NodeVersion = node
	}

	return node
}

// applyClusterBlockUpdates applies the in-place block changes of a ClusterUpdate.
func applyClusterBlockUpdates(c *gkedriver.Cluster, in *gkedriver.UpdateClusterInput) {
	if in.ReleaseChannel != nil {
		c.ReleaseChannel = in.ReleaseChannel
	}

	if in.MasterAuthorizedNetworksConfig != nil {
		c.MasterAuthorizedNetworksConfig = in.MasterAuthorizedNetworksConfig
		mirrorAuthorizedNetworks(c)
	}

	if in.WorkloadIdentityConfig != nil {
		c.WorkloadIdentityConfig = in.WorkloadIdentityConfig
	}

	if len(in.Locations) > 0 {
		c.Locations = append([]string(nil), in.Locations...)
	}

	if len(in.AddonsConfig) > 0 {
		c.AddonsConfig = mergeAddons(c.AddonsConfig, in.AddonsConfig)
	}

	applyPatches(c, in.Patches)
	removePodRanges(c, in.RemovePodRanges)

	if len(in.ControlPlaneEndpointsConfig) > 0 {
		setControlPlaneEndpoints(c, in.ControlPlaneEndpointsConfig)
	}
}

// rollNodePoolVersions applies version to the cluster's node pools and opens
// their reconcile settle windows. When nodePoolID is set only that pool rolls;
// otherwise every pool in the cluster does.
func (m *Mock) rollNodePoolVersions(
	location, clusterName, nodePoolID, version string, now time.Time, settleDur time.Duration,
) {
	defer m.syncNodes(location, clusterName)

	m.mu.Lock()
	defer m.mu.Unlock()

	prefix := location + "/" + clusterName + "/"
	for _, k := range sortedKeys(m.nodePools) {
		if !hasPrefix(k, prefix) {
			continue
		}

		np, ok := m.nodePools.Get(k)
		if !ok {
			continue
		}

		if nodePoolID != "" && np.Name != nodePoolID {
			continue
		}

		np.Version = version
		m.nodePools.Set(k, np)
		m.nodePoolSettle.Begin(k, statusReconciling, now, settleDur)
	}
}

// syncK8sVersionLocked points the cluster's /version at its master version,
// the stub default when none was set. A version the data plane can't parse,
// such as "latest", leaves /version as it was. Caller holds m.mu.
func (m *Mock) syncK8sVersionLocked(key, masterVersion string) {
	uid, ok := m.k8sUIDs[key]
	if !ok || m.k8sAPI == nil {
		return
	}

	if masterVersion == "" {
		masterVersion = gkedriver.StubMasterVer
	}

	m.k8sAPI.SetClusterVersion(uid, k8sdriver.DistributionGKE, masterVersion)
}

// sortedKeys returns the store's keys in order, so node addresses are assigned
// the same way on every run.
func sortedKeys(s *memstore.Store[gkedriver.NodePool]) []string {
	keys := s.Keys()
	sort.Strings(keys)

	return keys
}

// DeleteCluster removes a cluster and its node pools.
func (m *Mock) DeleteCluster(ctx context.Context, location, name string) (*gkedriver.Operation, error) {
	defer m.syncNodes(location, name)

	release := m.holdGroupSync(ctx, location, name)
	defer release()

	pools, err := m.removeCluster(location, name)
	if err != nil {
		return nil, err
	}

	for i := range pools {
		m.removeNodeGroups(ctx, &pools[i], pools[i].Zones())
	}

	return m.recordOperation("DELETE_CLUSTER", location,
		"locations/"+location+"/clusters/"+name)
}

// removeCluster drops the cluster with its node pools and Kubernetes state, and
// returns the pools it had.
func (m *Mock) removeCluster(location, name string) ([]gkedriver.NodePool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterKey(location, name)
	if !m.clusters.Has(key) {
		return nil, cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", name, location)
	}

	pools := m.poolsWithLocked(location, name, nil, nil)

	m.clusters.Delete(key)
	m.clusterSettle.Clear(key)

	prefix := location + "/" + name + "/"
	for _, k := range m.nodePools.Keys() {
		if hasPrefix(k, prefix) {
			m.nodePools.Delete(k)
			m.nodePoolSettle.Clear(k)
		}
	}

	// Wave 2: tear down the cluster's Kubernetes data-plane state alongside
	// the control-plane record.
	if uid, ok := m.k8sUIDs[key]; ok && m.k8sAPI != nil {
		m.k8sAPI.DeregisterCluster(uid)
		delete(m.k8sUIDs, key)
	}

	return pools, nil
}

// SetClusterLogging implements :setLogging (logging-service URI).
func (m *Mock) SetClusterLogging(_ context.Context, location, name, service string) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.LoggingService = service
	})
}

// SetClusterMonitoring implements :setMonitoring (monitoring-service URI).
func (m *Mock) SetClusterMonitoring(_ context.Context, location, name, service string) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.MonitoringService = service
	})
}

// SetMasterAuth implements :setMasterAuth (basic-auth username/password).
func (m *Mock) SetMasterAuth(_ context.Context, location, name, username string) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.MasterUsername = username
	})
}

// SetLegacyAbac implements :setLegacyAbac.
func (m *Mock) SetLegacyAbac(_ context.Context, location, name string, enabled bool) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.LegacyAbacEnabled = enabled
	})
}

// SetResourceLabels implements :setResourceLabels. fingerprint must match the
// cluster's current label fingerprint (optimistic concurrency, as real GKE
// enforces); a missing or stale value fails with FAILED_PRECONDITION.
func (m *Mock) SetResourceLabels(
	_ context.Context, location, name string, labels map[string]string, fingerprint string,
) (*gkedriver.Operation, error) {
	if err := m.updateCluster(location, name, func(c *gkedriver.Cluster) error {
		if fingerprint == "" {
			return cerrors.New(cerrors.FailedPrecondition,
				"labelFingerprint is required: get the cluster to read its current fingerprint.")
		}

		if fingerprint != labelFingerprint(c.ResourceLabels) {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"labelFingerprint %q does not match current labels", fingerprint)
		}

		c.ResourceLabels = copyLabels(labels)

		return nil
	}); err != nil {
		return nil, err
	}

	return m.recordOperation(opTypeUpdateCluster, location,
		"locations/"+location+"/clusters/"+name)
}

// StartIPRotation implements :startIpRotation.
func (m *Mock) StartIPRotation(_ context.Context, location, name string) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.IPRotationActive = true
	})
}

// CompleteIPRotation implements :completeIpRotation.
func (m *Mock) CompleteIPRotation(_ context.Context, location, name string) (*gkedriver.Operation, error) {
	return m.mutateCluster(location, name, func(c *gkedriver.Cluster) {
		c.IPRotationActive = false
	})
}

func (m *Mock) mutateCluster(
	location, name string, fn func(*gkedriver.Cluster),
) (*gkedriver.Operation, error) {
	return m.mutateClusterOp(opTypeUpdateCluster, location, name, fn)
}

// mutateClusterOp applies fn to a cluster, advances its etag and records an
// operation of opType.
func (m *Mock) mutateClusterOp(
	opType, location, name string, fn func(*gkedriver.Cluster),
) (*gkedriver.Operation, error) {
	if err := m.updateCluster(location, name, func(c *gkedriver.Cluster) error {
		fn(c)

		return nil
	}); err != nil {
		return nil, err
	}

	return m.recordOperation(opType, location,
		"locations/"+location+"/clusters/"+name)
}

// updateCluster applies fn to a cluster and advances its etag. An error of fn
// leaves the cluster as it was.
func (m *Mock) updateCluster(location, name string, fn func(*gkedriver.Cluster) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterKey(location, name)

	c, ok := m.clusters.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", name, location)
	}

	if err := fn(&c); err != nil {
		return err
	}

	bumpEtag(&c)
	m.clusters.Set(key, c)

	return nil
}

// CreateNodePool registers a new node pool inside an existing cluster.
func (m *Mock) CreateNodePool(
	ctx context.Context, location, clusterName string, spec *gkedriver.NodePoolSpec,
) (*gkedriver.NodePool, *gkedriver.Operation, error) {
	if spec.Name == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "node pool name is required")
	}

	if err := validateNodePoolSpec(spec); err != nil {
		return nil, nil, err
	}

	now, settleDur := m.opts.Clock.Now().UTC(), m.opts.SettleDuration(settle.DefaultGKENodePoolSettle)

	defer m.syncNodes(location, clusterName)

	np, err := m.addNodePool(ctx, location, clusterName, spec, now, settleDur)
	if err != nil {
		return nil, nil, err
	}

	op, err := m.recordOperationAsync("CREATE_NODE_POOL", location,
		"locations/"+location+"/clusters/"+clusterName+"/nodePools/"+spec.Name, now, settleDur)
	if err != nil {
		return nil, nil, err
	}

	return np, op, nil
}

// addNodePool builds and saves the node pool of spec. It holds the cluster's
// key, so no other create in the cluster runs while its instance groups are
// made. The cluster can still be deleted or moved in that time: the pool is then
// built again, and the groups of the old one are removed.
func (m *Mock) addNodePool(
	ctx context.Context, location, clusterName string, spec *gkedriver.NodePoolSpec, now time.Time, settleDur time.Duration,
) (*gkedriver.NodePool, error) {
	release := m.creates.HoldKeys(ctx, clusterKey(location, clusterName))
	defer release()

	for {
		m.awaitGroupSync(ctx, location, clusterName)

		m.mu.RLock()
		_, planned, err := m.newNodePoolLocked(location, clusterName, spec, now)
		m.mu.RUnlock()

		if err != nil {
			return nil, err
		}

		planned.GroupProject = scope.ProjectOr(ctx, m.opts.ProjectID)

		undo, err := m.createNodeGroups(ctx, []gkedriver.NodePool{planned})
		if err != nil {
			return nil, err
		}

		// A change of the cluster's groups sees the pool, or runs before it is stored.
		stored := m.holdGroupSync(ctx, location, clusterName)
		out, err := m.storeNodePool(location, clusterName, spec, &planned, now, settleDur)

		stored()

		if out != nil {
			return out, nil
		}

		undo()

		if err != nil {
			return nil, err
		}
	}
}

// storeNodePool saves the node pool of spec if its zones still match the plan. It
// returns neither a pool nor an error when the zones changed.
func (m *Mock) storeNodePool(
	location, clusterName string, spec *gkedriver.NodePoolSpec, planned *gkedriver.NodePool, now time.Time, settleDur time.Duration,
) (*gkedriver.NodePool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, np, err := m.newNodePoolLocked(location, clusterName, spec, now)
	if err != nil || !slices.Equal(np.Zones(), planned.Zones()) {
		return nil, err
	}

	cKey := clusterKey(location, clusterName)
	npKey := nodePoolKey(location, clusterName, spec.Name)

	np.GroupProject = planned.GroupProject
	m.nodePools.Set(npKey, np)
	m.nodePoolSettle.Begin(npKey, statusProvisioning, now, settleDur)

	cluster.NodePoolNames = append(cluster.NodePoolNames, np.Name)
	bumpEtag(&cluster)
	m.clusters.Set(cKey, cluster)

	out := np
	out.Status = m.nodePoolState(npKey, out.Status)

	return &out, nil
}

// newNodePoolLocked checks spec against its cluster and returns the cluster and
// the pool that would join it. Caller holds m.mu.
func (m *Mock) newNodePoolLocked(
	location, clusterName string, spec *gkedriver.NodePoolSpec, now time.Time,
) (gkedriver.Cluster, gkedriver.NodePool, error) {
	var none gkedriver.NodePool

	cKey := clusterKey(location, clusterName)

	cluster, ok := m.clusters.Get(cKey)
	if !ok {
		return cluster, none, cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", clusterName, location)
	}

	npKey := nodePoolKey(location, clusterName, spec.Name)
	if _, exists := m.nodePools.Get(npKey); exists {
		return cluster, none, cerrors.Newf(cerrors.AlreadyExists, "node pool %q already exists in cluster %q", spec.Name, clusterName)
	}

	poolSpec := *spec

	poolChannel := ""
	if cluster.ReleaseChannel != nil {
		poolChannel = cluster.ReleaseChannel.Channel
	}

	pv, err := resolvePoolVersion(poolSpec.Version, poolChannel, masterOrStub(cluster.MasterVersion), cluster.NodeVersion)
	if err != nil {
		return cluster, none, err
	}

	poolSpec.Version = pv

	if err := validateLocations(location, poolSpec.Locations); err != nil {
		return cluster, none, err
	}

	np := nodePoolFromSpec(&poolSpec, clusterName, location, cluster.Locations, now)
	if err := checkClusterTotal(cluster.Autopilot, m.poolsWithLocked(location, clusterName, &np, nil)); err != nil {
		return cluster, none, err
	}

	return cluster, np, nil
}

// GetNodePool returns one node pool.
func (m *Mock) GetNodePool(_ context.Context, location, clusterName, name string) (*gkedriver.NodePool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	key := nodePoolKey(location, clusterName, name)

	np, ok := m.nodePools.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "node pool %q not found in cluster %q", name, clusterName)
	}

	out := np
	out.Status = m.nodePoolState(key, out.Status)

	return &out, nil
}

// ListNodePools returns all node pools in a cluster. Real GKE 404s
// nodePools.list on a nonexistent cluster rather than answering an empty
// collection, so the cluster's presence is checked first.
func (m *Mock) ListNodePools(_ context.Context, location, clusterName string) ([]gkedriver.NodePool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.clusters.Has(clusterKey(location, clusterName)) {
		return nil, cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", clusterName, location)
	}

	prefix := location + "/" + clusterName + "/"
	all := m.nodePools.All()

	out := make([]gkedriver.NodePool, 0, len(all))

	//nolint:gocritic // map values are sized for accuracy.
	for k, np := range all {
		if hasPrefix(k, prefix) {
			np.Status = m.nodePoolState(k, np.Status)
			out = append(out, np)
		}
	}

	// Deterministic order matching real GKE, which lists pools in creation
	// order (default-pool first, then added pools). Map iteration is random, so
	// sort by creation time, breaking ties by name.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}

		return out[i].Name < out[j].Name
	})

	return out, nil
}

// UpdateNodePool applies a partial update.
func (m *Mock) UpdateNodePool(
	ctx context.Context, location, clusterName, name string, input *gkedriver.UpdateNodePoolInput,
) (*gkedriver.Operation, error) {
	release := m.holdGroupSync(ctx, location, clusterName)
	defer release()

	channel, _, err := m.versionContext(location, clusterName)
	if err != nil {
		return nil, err
	}

	nodeVersion, err := resolveNodeVersion(input.NodeVersion, channel)
	if err != nil {
		return nil, err
	}

	if verr := validateNodePoolUpdate(location, input); verr != nil {
		return nil, verr
	}

	return m.withGroupsResynced(ctx, location, clusterName, name, movePools(input.Locations), func() (*gkedriver.Operation, error) {
		return m.mutateNodePool(location, clusterName, name, opTypeUpgradeNodes, func(np *gkedriver.NodePool) {
			switch nodeVersion {
			case "":
			case "-":
				np.Version = m.clusterMasterVersionLocked(location, clusterName)
			default:
				np.Version = nodeVersion
			}

			applyNodePoolUpdate(np, input)
		})
	})
}

// validateNodePoolUpdate checks the locations and upgrade settings of an update.
func validateNodePoolUpdate(location string, in *gkedriver.UpdateNodePoolInput) error {
	if err := validateLocations(location, in.Locations); err != nil {
		return err
	}

	if err := validateNodeConfigExtra(in.NodeConfigExtra); err != nil {
		return err
	}

	return validateUpgradeSettings(in.UpgradeSettings)
}

// applyNodePoolUpdate applies the non-version fields of an update.
func applyNodePoolUpdate(np *gkedriver.NodePool, in *gkedriver.UpdateNodePoolInput) {
	if in.MachineType != "" {
		np.MachineType = in.MachineType
	}

	if in.ImageType != "" {
		np.ImageType = in.ImageType
	}

	if in.DiskSizeGB > 0 {
		np.DiskSizeGB = in.DiskSizeGB
	}

	if in.Tags != nil {
		np.Tags = append([]string(nil), in.Tags...)
	}

	if len(in.Locations) > 0 {
		np.Locations = append([]string(nil), in.Locations...)
	}

	if in.UpgradeSettings != nil {
		np.UpgradeSettings = upgradeSettingsOrDefault(in.UpgradeSettings)
	}

	if in.Labels != nil {
		np.Labels = copyLabels(in.Labels)
	}

	np.NodeConfigExtra = mergeExtra(np.NodeConfigExtra, in.NodeConfigExtra)
	np.NetworkConfig = mergeExtra(np.NetworkConfig, in.NetworkConfig)
	np.Extra = mergeExtra(np.Extra, in.Extra)

	if len(in.NodeImage) > 0 {
		np.NodeConfigExtra = withExtra(np.NodeConfigExtra, nodeImageConfigKey, in.NodeImage)
	}
}

// clusterMasterVersionLocked returns the cluster's master version. Caller holds m.mu.
func (m *Mock) clusterMasterVersionLocked(location, name string) string {
	c, ok := m.clusters.Get(clusterKey(location, name))
	if !ok {
		return gkedriver.StubMasterVer
	}

	return masterOrStub(c.MasterVersion)
}

// touchClusterLocked advances the cluster etag after a change to one of its node
// pools. Caller holds m.mu.
func (m *Mock) touchClusterLocked(location, name string) {
	key := clusterKey(location, name)
	if c, ok := m.clusters.Get(key); ok {
		bumpEtag(&c)
		m.clusters.Set(key, c)
	}
}

// versionContext returns the release channel and master version of a cluster.
func (m *Mock) versionContext(location, name string) (channel, master string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.clusters.Get(clusterKey(location, name))
	if !ok {
		return "", "", cerrors.Newf(cerrors.NotFound, "cluster %q not found in %q", name, location)
	}

	if c.ReleaseChannel != nil {
		channel = c.ReleaseChannel.Channel
	}

	return channel, masterOrStub(c.MasterVersion), nil
}

// resolvePoolVersion resolves a node pool's requested version. Empty keeps
// fallback; "-" means the cluster's master version; "latest" and aliases resolve
// within the cluster's channel.
func resolvePoolVersion(requested, channel, master, fallback string) (string, error) {
	switch requested {
	case "":
		return fallback, nil
	case "-":
		return master, nil
	}

	return resolveNodeVersion(requested, channel)
}

// masterOrStub falls back to the default version when none is recorded.
func masterOrStub(v string) string {
	if v == "" {
		return gkedriver.StubMasterVer
	}

	return v
}

// DeleteNodePool removes a node pool.
func (m *Mock) DeleteNodePool(ctx context.Context, location, clusterName, name string) (*gkedriver.Operation, error) {
	defer m.syncNodes(location, clusterName)

	release := m.holdGroupSync(ctx, location, clusterName)
	defer release()

	np, err := m.removeNodePool(location, clusterName, name)
	if err != nil {
		return nil, err
	}

	m.removeNodeGroups(ctx, &np, np.Zones())

	return m.recordOperation("DELETE_NODE_POOL", location,
		"locations/"+location+"/clusters/"+clusterName+"/nodePools/"+name)
}

// removeNodePool drops a node pool and its name in the cluster, and returns the
// pool.
func (m *Mock) removeNodePool(location, clusterName, name string) (gkedriver.NodePool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	npKey := nodePoolKey(location, clusterName, name)

	np, ok := m.nodePools.Get(npKey)
	if !ok {
		return np, cerrors.Newf(cerrors.NotFound, "node pool %q not found in cluster %q", name, clusterName)
	}

	m.nodePools.Delete(npKey)
	m.nodePoolSettle.Clear(npKey)

	if cluster, ok := m.clusters.Get(clusterKey(location, clusterName)); ok {
		cluster.NodePoolNames = removeString(cluster.NodePoolNames, name)
		bumpEtag(&cluster)
		m.clusters.Set(clusterKey(location, clusterName), cluster)
	}

	return np, nil
}

// SetNodePoolSize resizes a node pool to count nodes.
func (m *Mock) SetNodePoolSize(
	ctx context.Context, location, clusterName, name string, count int64,
) (*gkedriver.Operation, error) {
	if count < 0 {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'node_count': %d. Node count must be non-negative.", count)
	}

	release := m.holdGroupSync(ctx, location, clusterName)
	defer release()

	resize := func(np *gkedriver.NodePool) {
		if np.Name == name {
			np.NodeCount = count
		}
	}

	m.mu.RLock()
	err := m.checkResizeLocked(location, clusterName, resize)
	m.mu.RUnlock()

	if err != nil {
		return nil, err
	}

	return m.withGroupsResynced(ctx, location, clusterName, name, resize, func() (*gkedriver.Operation, error) {
		return m.mutateNodePool(location, clusterName, name, "SET_NODE_POOL_SIZE", resize)
	})
}

// SetNodePoolAutoscaling toggles autoscaling and bounds.
func (m *Mock) SetNodePoolAutoscaling(
	ctx context.Context, location, clusterName, name string, on bool, minNodes, maxNodes int64,
) (*gkedriver.Operation, error) {
	current, err := m.GetNodePool(ctx, location, clusterName, name)
	if err != nil {
		return nil, err
	}

	if err := checkPoolZoneCount("autoscaling.max_node_count", current.MachineType, maxNodes); err != nil {
		return nil, err
	}

	return m.mutateNodePool(location, clusterName, name, opTypeUpdateCluster, func(np *gkedriver.NodePool) {
		np.AutoscalingOn = on
		np.AutoscalingMin = minNodes
		np.AutoscalingMax = maxNodes
		np.AutoscalingConfigured = true
	})
}

// SetNodePoolManagement toggles auto-upgrade and auto-repair.
func (m *Mock) SetNodePoolManagement(
	_ context.Context, location, clusterName, name string, autoUpgrade, autoRepair bool,
) (*gkedriver.Operation, error) {
	return m.mutateNodePool(location, clusterName, name, "SET_NODE_POOL_MANAGEMENT", func(np *gkedriver.NodePool) {
		np.AutoUpgrade = autoUpgrade
		np.AutoRepair = autoRepair
	})
}

// RollbackNodePool flags an in-progress upgrade as rolled back.
func (m *Mock) RollbackNodePool(_ context.Context, location, clusterName, name string) (*gkedriver.Operation, error) {
	return m.mutateNodePool(location, clusterName, name, opTypeUpgradeNodes, func(np *gkedriver.NodePool) {
		np.UpgradeRolledBack = true
	})
}

// mutateNodePool applies fn to a node pool and records the operation it
// triggers. Real GKE surfaces RECONCILING while any node-pool mutation (resize,
// autoscaling toggle, management change, upgrade/rollback) is in flight, so a
// brief RECONCILING settle window overlays the pool's status here too: the
// mutated field (e.g. NodeCount) itself is applied immediately so a synchronous
// currentNodeCount read reflects the new value right away.
func (m *Mock) mutateNodePool(
	location, clusterName, name, opType string, fn func(*gkedriver.NodePool),
) (*gkedriver.Operation, error) {
	now, settleDur := m.opts.Clock.Now().UTC(), m.opts.SettleDuration(settle.DefaultGKEReconcileSettle)

	defer m.syncNodes(location, clusterName)

	if err := m.updateNodePool(location, clusterName, name, fn, now, settleDur); err != nil {
		return nil, err
	}

	return m.recordOperationAsync(opType, location,
		"locations/"+location+"/clusters/"+clusterName+"/nodePools/"+name, now, settleDur)
}

// updateNodePool applies fn to a node pool and starts its settle window.
func (m *Mock) updateNodePool(
	location, clusterName, name string, fn func(*gkedriver.NodePool), now time.Time, settleDur time.Duration,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := nodePoolKey(location, clusterName, name)

	np, ok := m.nodePools.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "node pool %q not found in cluster %q", name, clusterName)
	}

	fn(&np)

	if err := m.checkResizeLocked(location, clusterName, func(p *gkedriver.NodePool) {
		if p.Name == name {
			*p = np
		}
	}); err != nil {
		return err
	}

	m.nodePools.Set(key, np)
	m.touchClusterLocked(location, clusterName)

	m.nodePoolSettle.Begin(key, statusReconciling, now, settleDur)

	return nil
}

// GetOperation returns a GKE operation only in the location that started it.
func (m *Mock) GetOperation(ctx context.Context, location, name string) (*gkedriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, operationService, name)
	if err != nil {
		return nil, err
	}

	if rec.Parent != operationParents+"/"+location {
		return nil, cerrors.Newf(cerrors.NotFound, "operation %q not found in %q", name, location)
	}

	return m.toOperation(rec), nil
}

// ListOperations returns all operations in a location ("-" for all), oldest
// first.
func (m *Mock) ListOperations(ctx context.Context, location string) ([]gkedriver.Operation, error) {
	parent, filter := operationParents+"/"+location, opdriver.Filter{Service: operationService}
	if location == "" || location == "-" {
		parent, filter.ParentPrefix = operationParents, true
	}

	recs, err := m.ops.ListOperations(ctx, parent, filter)
	if err != nil {
		return nil, err
	}

	out := make([]gkedriver.Operation, 0, len(recs))
	for i := range recs {
		out = append(out, *m.toOperation(&recs[i]))
	}

	return out, nil
}

// CancelOperation cancels a running node pool upgrade. The changes already
// made to the pool stay in place.
func (m *Mock) CancelOperation(ctx context.Context, location, name string) error {
	op, err := m.GetOperation(ctx, location, name)
	if err != nil {
		return err
	}

	switch op.Status {
	case opStatusDone:
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Operation %q has already completed and can not be canceled.", name)
	case opStatusAborting:
		return nil
	}

	if op.OperationType != opTypeUpgradeNodes {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Operation %q of type %s can not be canceled: only node pool upgrade operations support cancellation.",
			name, op.OperationType)
	}

	_, err = m.ops.CancelOperation(ctx, name)

	return err
}

// helpers

func clusterKey(location, name string) string {
	return location + "/" + name
}

func nodePoolKey(location, clusterName, name string) string {
	return location + "/" + clusterName + "/" + name
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

func defaultIfEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

func defaultIfZero(v, fallback int64) int64 {
	if v == 0 {
		return fallback
	}

	return v
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}

	return *v
}

// labelFingerprint returns a deterministic opaque hash of a cluster's resource
// labels. Real GKE returns such a fingerprint on cluster reads and requires it
// on :setResourceLabels for optimistic concurrency; the mock derives it from
// the sorted key=value pairs so it is stable across reads and changes whenever
// the labels change. An empty label set hashes deterministically too.
func labelFingerprint(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	h := fnv.New64a()
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{'='})
		_, _ = h.Write([]byte(labels[k]))
		_, _ = h.Write([]byte{'\n'})
	}

	return fmt.Sprintf("%016x", h.Sum64())
}

func copyLabels(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

func removeString(items []string, target string) []string {
	out := items[:0]

	for _, s := range items {
		if s != target {
			out = append(out, s)
		}
	}

	return out
}
