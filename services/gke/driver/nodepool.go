package driver

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"strconv"
	"time"

	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Node pool upgrade strategies.
const (
	StrategySurge     = "SURGE"
	StrategyBlueGreen = "BLUE_GREEN"
)

// NodePool is the in-memory representation of a GKE node pool.
type NodePool struct {
	// GroupProject is the Compute project chosen when this pool was created.
	GroupProject string `json:"groupProject,omitempty"`
	Name         string
	ClusterName  string
	Location     string
	NodeCount    int64
	MachineType  string
	DiskSizeGB   int64
	OauthScopes  []string
	// ImageType/Tags/Metadata/ServiceAccount/Labels round-trip the remaining
	// node_config fields the Terraform google provider reads back. ImageType and
	// ServiceAccount are computed (default COS_CONTAINERD / "default") so a bare
	// pool still converges; Labels forces a cluster/pool replacement when it
	// vanishes on read, so it must survive the round-trip.
	ImageType      string
	Tags           []string
	Metadata       map[string]string
	ServiceAccount string
	Labels         map[string]string
	// NodeConfigExtra holds the other node_config blocks (taints, kubeletConfig,
	// workloadMetadataConfig, ...) as sent.
	NodeConfigExtra       map[string]json.RawMessage
	Version               string
	AutoscalingMin        int64
	AutoscalingMax        int64
	AutoscalingOn         bool
	AutoscalingConfigured bool
	AutoUpgrade           bool
	AutoRepair            bool
	Status                string
	UpgradeRolledBack     bool
	CreatedAt             time.Time

	// Locations are the zones the pool runs in; MaxPodsPerNode is the pods-per-node
	// limit; UpgradeSettings and NetworkConfig round-trip as the request set them.
	Locations       []string
	MaxPodsPerNode  int64
	UpgradeSettings UpgradeSettings
	NetworkConfig   map[string]json.RawMessage
	// Extra holds the other pool blocks (maintenancePolicy, nodeDrainConfig,
	// queuedProvisioning, ...) as sent.
	Extra map[string]json.RawMessage
}

// UpgradeSettings controls how a node pool is upgraded.
type UpgradeSettings struct {
	MaxSurge       int64           `json:"maxSurge,omitempty"`
	MaxUnavailable int64           `json:"maxUnavailable,omitempty"`
	Strategy       string          `json:"strategy,omitempty"`
	BlueGreen      json.RawMessage `json:"blueGreenSettings,omitempty"`
}

// NodeTaint mirrors container/v1.NodeTaint.
type NodeTaint struct {
	Key    string `json:"key,omitempty"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect,omitempty"`
}

// NodeConfigSpec captures the cluster-level nodeConfig that seeds the
// auto-created default node pool when no explicit node pools are given.
type NodeConfigSpec struct {
	MachineType    string
	DiskSizeGB     int64
	OauthScopes    []string
	ImageType      string
	Tags           []string
	Metadata       map[string]string
	ServiceAccount string
	Labels         map[string]string
	Extra          map[string]json.RawMessage
}

// NodePoolManagement captures the node auto-management flags a create request
// may set. A nil pointer means the request omitted the management block, so the
// mock applies GKE's true/true defaults.
type NodePoolManagement struct {
	AutoUpgrade bool
	AutoRepair  bool
}

// NodePoolSpec captures the node-pool fields we keep when bootstrapping a
// cluster from a CreateClusterRequest.
type NodePoolSpec struct {
	Name string
	// InitialNodeCount is a pointer so an explicit 0 (autoscale-from-zero
	// pool) survives; nil means the field was absent and the GKE default
	// applies. See nodePoolFromSpec.
	InitialNodeCount *int64
	MachineType      string
	DiskSizeGB       int64
	OauthScopes      []string
	ImageType        string
	Tags             []string
	Metadata         map[string]string
	ServiceAccount   string
	Labels           map[string]string
	Version          string
	AutoscalingMin   int64
	AutoscalingMax   int64
	AutoscalingOn    bool
	Management       *NodePoolManagement
	Locations        []string
	MaxPodsPerNode   *int64
	UpgradeSettings  *UpgradeSettings
	NetworkConfig    map[string]json.RawMessage
	NodeConfigExtra  map[string]json.RawMessage
	Extra            map[string]json.RawMessage
}

// UpdateNodePoolInput captures the subset of UpdateNodePool we honor. Empty or
// nil fields leave the pool unchanged.
type UpdateNodePoolInput struct {
	NodeVersion     string
	MachineType     string
	ImageType       string
	DiskSizeGB      int64
	Tags            []string
	Locations       []string
	UpgradeSettings *UpgradeSettings
	// Labels replaces the pool's node labels when non-nil. NodeConfigExtra
	// replaces the node_config blocks it names.
	Labels          map[string]string
	NodeConfigExtra map[string]json.RawMessage
	// NodeImage merges into node_config.nodeImageConfig. NetworkConfig and
	// Extra replace the pool members they name.
	NodeImage     json.RawMessage
	NetworkConfig map[string]json.RawMessage
	Extra         map[string]json.RawMessage
}

type computeKey struct{}

// WithCompute binds the Compute service served alongside GKE to this request.
// A GKE driver can be shared by servers with different Compute drivers.
func WithCompute(ctx context.Context, compute computedriver.Compute) context.Context {
	return context.WithValue(ctx, computeKey{}, compute)
}

// ComputeFrom returns the server's Compute service, or nil for a library call.
func ComputeFrom(ctx context.Context) computedriver.Compute {
	compute, _ := ctx.Value(computeKey{}).(computedriver.Compute)

	return compute
}

// InstanceGroupName is the name of the managed instance group that runs a node
// pool's nodes in each of its zones. Real GKE names it
// "gke-<cluster>-<pool>-<hash>-grp"; the hash here comes from the pool's
// identity, so a pool always maps to the same group.
func InstanceGroupName(location, cluster, pool string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(location + "/" + cluster + "/" + pool))

	return "gke-" + cluster + "-" + pool + "-" + strconv.FormatUint(uint64(h.Sum32()), 16) + "-grp"
}

// BaseInstanceName starts the names of the pool's nodes.
func (np *NodePool) BaseInstanceName() string {
	return "gke-" + np.ClusterName + "-" + np.Name
}

// Zones returns the zones the pool runs in: its own locations, or the
// location-derived default when none are stored.
func (np *NodePool) Zones() []string {
	if len(np.Locations) > 0 {
		return append([]string(nil), np.Locations...)
	}

	return DefaultLocations(np.Location)
}
