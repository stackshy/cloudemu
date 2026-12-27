package gke

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/k8spki"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gke"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// gkeCluster mirrors google.golang.org/api/container/v1.Cluster's wire shape
// for the fields we honor. Anything we don't care about round-trips as zero
// values via the standard json package.
type gkeCluster struct {
	Name              string            `json:"name,omitempty"`
	ID                string            `json:"id,omitempty"`
	Description       string            `json:"description,omitempty"`
	Location          string            `json:"location,omitempty"`
	Zone              string            `json:"zone,omitempty"`
	Network           string            `json:"network,omitempty"`
	Subnetwork        string            `json:"subnetwork,omitempty"`
	InitialNodeCount  *int64            `json:"initialNodeCount,omitempty"`
	NodeConfig        *gkeNodeConfig    `json:"nodeConfig,omitempty"`
	CurrentNodeCount  int64             `json:"currentNodeCount,omitempty"`
	LoggingService    string            `json:"loggingService,omitempty"`
	MonitoringService string            `json:"monitoringService,omitempty"`
	ResourceLabels    map[string]string `json:"resourceLabels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint,omitempty"`
	NodePools         []gkeNodePool     `json:"nodePools,omitempty"`
	NodeIpv4CIDRSize  int64             `json:"nodeIpv4CidrSize,omitempty"`
	ClusterIpv4Cidr   string            `json:"clusterIpv4Cidr,omitempty"`
	ServicesIpv4Cidr  string            `json:"servicesIpv4Cidr,omitempty"`
	Endpoint          string            `json:"endpoint,omitempty"`
	MasterAuth        *gkeMasterAuth    `json:"masterAuth,omitempty"`
	Status            string            `json:"status,omitempty"`
	SelfLink          string            `json:"selfLink,omitempty"`
	CurrentMasterVer  string            `json:"currentMasterVersion,omitempty"`
	CurrentNodeVer    string            `json:"currentNodeVersion,omitempty"`
	CreateTime        string            `json:"createTime,omitempty"`
	Etag              string            `json:"etag,omitempty"`
	Locations         []string          `json:"locations,omitempty"`
	// InitialClusterVersion is request-only; the resolved version is reported
	// through currentMasterVersion / currentNodeVersion.
	InitialClusterVersion string `json:"initialClusterVersion,omitempty"`

	IPAllocationPolicy             *gke.IPAllocationPolicy             `json:"ipAllocationPolicy,omitempty"`
	PrivateClusterConfig           *gke.PrivateClusterConfig           `json:"privateClusterConfig,omitempty"`
	ReleaseChannel                 *gke.ReleaseChannel                 `json:"releaseChannel,omitempty"`
	WorkloadIdentityConfig         *gke.WorkloadIdentityConfig         `json:"workloadIdentityConfig,omitempty"`
	Autopilot                      *gke.Autopilot                      `json:"autopilot,omitempty"`
	MasterAuthorizedNetworksConfig *gke.MasterAuthorizedNetworksConfig `json:"masterAuthorizedNetworksConfig,omitempty"`
	AddonsConfig                   map[string]json.RawMessage          `json:"addonsConfig,omitempty"`

	// Extra holds the passthrough blocks (see passthroughKeys) the emulator
	// stores and returns verbatim.
	Extra map[string]json.RawMessage `json:"-"`
	// LegacyAbac and NetworkConfig are ALWAYS emitted (non-omitempty pointers)
	// because real GKE always returns them, and the official Terraform google
	// provider dereferences cluster.LegacyAbac.Enabled and cluster.NetworkConfig.
	// Network/Subnetwork unconditionally on read. A nil either one panics the
	// provider on the very first google_container_cluster apply.
	LegacyAbac    *gkeLegacyAbac    `json:"legacyAbac"`
	NetworkConfig *gkeNetworkConfig `json:"networkConfig"`
}

// gkeLegacyAbac mirrors container/v1.LegacyAbac. Real GKE returns this object on
// every cluster (an empty {} when disabled); the provider reads .Enabled off it
// without a nil check.
type gkeLegacyAbac struct {
	Enabled bool `json:"enabled,omitempty"`
}

// gkeNetworkConfig mirrors the subset of container/v1.NetworkConfig the Terraform
// provider reads unconditionally. Real GKE always returns a networkConfig with
// the resolved network/subnetwork; the provider sources the `network`/`subnetwork`
// attributes from here (not the deprecated top-level fields).
type gkeNetworkConfig struct {
	Network    string `json:"network,omitempty"`
	Subnetwork string `json:"subnetwork,omitempty"`
	// Extra carries the other requested networkConfig fields (datapathProvider,
	// enableIntraNodeVisibility, ...) verbatim.
	Extra map[string]json.RawMessage `json:"-"`
}

// UnmarshalJSON keeps every networkConfig field the request carried.
func (n *gkeNetworkConfig) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}

	n.Network = rawString(raw["network"])
	n.Subnetwork = rawString(raw["subnetwork"])

	delete(raw, "network")
	delete(raw, "subnetwork")

	if len(raw) > 0 {
		n.Extra = raw
	}

	return nil
}

// MarshalJSON emits the resolved network/subnetwork plus the stored extras.
func (n gkeNetworkConfig) MarshalJSON() ([]byte, error) {
	out := make(map[string]json.RawMessage)
	for k, v := range n.Extra {
		out[k] = v
	}

	if n.Network != "" {
		out["network"], _ = json.Marshal(n.Network)
	}

	if n.Subnetwork != "" {
		out["subnetwork"], _ = json.Marshal(n.Subnetwork)
	}

	return json.Marshal(out)
}

func rawString(b json.RawMessage) string {
	var s string
	_ = json.Unmarshal(b, &s)

	return s
}

// Cluster and node pool members the emulator stores as sent and names twice.
const (
	autoscalingKey        = "autoscaling"
	nodeDrainConfigKey    = "nodeDrainConfig"
	queuedProvisioningKey = "queuedProvisioning"
)

// passthroughKeys are cluster blocks the emulator does not interpret but must
// return unchanged so clients (Terraform) see their configuration echoed.
var passthroughKeys = []string{ //nolint:gochecknoglobals // read-only table.
	"binaryAuthorization", "networkPolicy", "verticalPodAutoscaling", "shieldedNodes", "databaseEncryption",
	"loggingConfig", "monitoringConfig", "maintenancePolicy", "defaultMaxPodsConstraint", "notificationConfig",
	"securityPostureConfig", "nodePoolDefaults", "nodePoolAutoConfig", "meshCertificates", "costManagementConfig",
	"enableK8sBetaApis", "authenticatorGroupsConfig", "confidentialNodes", "identityServiceConfig",
	"resourceUsageExportConfig", "fleet", "enterpriseConfig", "secretManagerConfig", "controlPlaneEndpointsConfig",
	"userManagedKeysConfig", "anonymousAuthenticationConfig", "rbacBindingConfig", autoscalingKey, "clusterTelemetry",
	"enableTpu", "tpuConfig", "podAutoscaling", "protectConfig", "gkeAutoUpgradeConfig", "controlPlaneEgress",
	"parentProductConfig", "secretSyncConfig", "compliancePostureConfig", "managedOpentelemetryConfig",
	"managedMachineLearningDiagnosticsConfig", "nodeCreationConfig", "rollbackSafeUpgrade",
}

type gkeClusterAlias gkeCluster

//nolint:gochecknoglobals // read-only table.
var releaseChannels = []string{gke.ChannelRapid, gke.ChannelRegular, gke.ChannelStable, gke.ChannelExtended}

// UnmarshalJSON decodes the typed fields and captures the passthrough blocks.
func (c *gkeCluster) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*gkeClusterAlias)(c)); err != nil {
		return err
	}

	var err error

	c.Extra, err = membersOf(b, passthroughKeys)

	return err
}

// MarshalJSON emits the typed fields plus the stored passthrough blocks.
//
//nolint:gocritic // value receiver: handlers encode a gkeCluster value, which would skip a pointer-receiver marshaler.
func (c gkeCluster) MarshalJSON() ([]byte, error) {
	return marshalWithExtra(gkeClusterAlias(c), c.Extra)
}

type gkeMasterAuth struct {
	Username                string `json:"username,omitempty"`
	ClusterCaCertificate    string `json:"clusterCaCertificate,omitempty"`
	ClientCertificate       string `json:"clientCertificate,omitempty"`
	ClientKey               string `json:"clientKey,omitempty"`
	ClientCertificateConfig any    `json:"clientCertificateConfig,omitempty"`
}

type gkeNodePool struct {
	Name             string             `json:"name,omitempty"`
	Version          string             `json:"version,omitempty"`
	InitialNodeCount *int64             `json:"initialNodeCount,omitempty"`
	Locations        []string           `json:"locations,omitempty"`
	Config           *gkeNodeConfig     `json:"config,omitempty"`
	Autoscaling      *gkeAutoscaling    `json:"autoscaling,omitempty"`
	Management       *gkeNodeManagement `json:"management,omitempty"`
	Status           string             `json:"status,omitempty"`
	SelfLink         string             `json:"selfLink,omitempty"`

	MaxPodsConstraint *gkeMaxPodsConstraint      `json:"maxPodsConstraint,omitempty"`
	UpgradeSettings   *gke.UpgradeSettings       `json:"upgradeSettings,omitempty"`
	NetworkConfig     map[string]json.RawMessage `json:"networkConfig,omitempty"`
	// InstanceGroupUrls point at each backing zonal MIG. The Terraform google
	// provider derives node_count from the targetSize of the MIGs these resolve
	// to, so emitting them (with a matching MIG) is what stops node_count drift.
	InstanceGroupUrls []string `json:"instanceGroupUrls,omitempty"`

	// Extra carries the other pool blocks verbatim.
	Extra map[string]json.RawMessage `json:"-"`
}

// nodePoolExtraKeys are the NodePool members stored as sent.
var nodePoolExtraKeys = []string{ //nolint:gochecknoglobals // read-only table.
	"autopilotConfig", "bestEffortProvisioning", "maintenancePolicy", nodeDrainConfigKey, "placementPolicy",
	"podIpv4CidrSize", queuedProvisioningKey,
}

type gkeNodePoolAlias gkeNodePool

// UnmarshalJSON decodes the typed fields and captures the passthrough blocks.
func (n *gkeNodePool) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*gkeNodePoolAlias)(n)); err != nil {
		return err
	}

	var err error

	n.Extra, err = membersOf(b, nodePoolExtraKeys)

	return err
}

// MarshalJSON emits the typed fields plus the stored blocks.
//
//nolint:gocritic // value receiver so a gkeNodePool value marshals the same way.
func (n gkeNodePool) MarshalJSON() ([]byte, error) {
	return marshalWithExtra(gkeNodePoolAlias(n), n.Extra)
}

// gkeMaxPodsConstraint mirrors container/v1.MaxPodsConstraint. The count is an
// int64, which the wire carries as a decimal string; a bare number is accepted too.
type gkeMaxPodsConstraint struct {
	MaxPodsPerNode flexInt64 `json:"maxPodsPerNode"`
}

// flexInt64 decodes an int64 sent as either a JSON string or number, and
// encodes it as a string like every proto3 int64.
type flexInt64 int64

// UnmarshalJSON accepts "110" and 110.
func (f *flexInt64) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	if err != nil {
		return err
	}

	*f = flexInt64(n)

	return nil
}

// MarshalJSON encodes the value as a decimal string.
func (f flexInt64) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(strconv.FormatInt(int64(f), 10))), nil
}

type gkeNodeConfig struct {
	MachineType    string            `json:"machineType,omitempty"`
	DiskSizeGb     int64             `json:"diskSizeGb,omitempty"`
	OauthScopes    []string          `json:"oauthScopes,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	ImageType      string            `json:"imageType,omitempty"`
	Tags           []string          `json:"tags,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	ServiceAccount string            `json:"serviceAccount,omitempty"`

	// Extra carries every other node_config block verbatim.
	Extra map[string]json.RawMessage `json:"-"`
}

// nodeConfigKeys are the NodeConfig members with a typed field above.
var nodeConfigKeys = []string{ //nolint:gochecknoglobals // read-only table.
	"machineType", "diskSizeGb", "oauthScopes", "labels", "imageType", "tags", "metadata", "serviceAccount",
}

type gkeNodeConfigAlias gkeNodeConfig

// UnmarshalJSON decodes the typed fields and keeps the rest.
func (c *gkeNodeConfig) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*gkeNodeConfigAlias)(c)); err != nil {
		return err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}

	for _, k := range nodeConfigKeys {
		delete(raw, k)
	}

	if len(raw) > 0 {
		c.Extra = raw
	}

	return nil
}

// MarshalJSON emits the typed fields plus the stored blocks.
//
//nolint:gocritic // value receiver so a gkeNodeConfig value marshals the same way.
func (c gkeNodeConfig) MarshalJSON() ([]byte, error) {
	return marshalWithExtra(gkeNodeConfigAlias(c), c.Extra)
}

// membersOf returns the members of the object b named in keys, nil when none is.
func membersOf(b []byte, keys []string) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}

	var out map[string]json.RawMessage

	for _, k := range keys {
		if v, ok := raw[k]; ok {
			if out == nil {
				out = map[string]json.RawMessage{}
			}

			out[k] = v
		}
	}

	return out, nil
}

// marshalWithExtra encodes v and adds the extra members v did not set.
func marshalWithExtra(v any, extra map[string]json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(extra) == 0 {
		return b, err
	}

	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}

	for k, raw := range extra {
		if _, taken := out[k]; !taken {
			out[k] = raw
		}
	}

	return json.Marshal(out)
}

type gkeAutoscaling struct {
	// Enabled has no omitempty so a disabled pool still emits {enabled:false}
	// rather than dropping the field. Clients read it to confirm the disable.
	Enabled      bool  `json:"enabled"`
	MinNodeCount int64 `json:"minNodeCount,omitempty"`
	MaxNodeCount int64 `json:"maxNodeCount,omitempty"`
}

type gkeNodeManagement struct {
	AutoUpgrade bool `json:"autoUpgrade,omitempty"`
	AutoRepair  bool `json:"autoRepair,omitempty"`
}

// Request envelopes: only the fields we read are listed here.

type createClusterReq struct {
	Cluster *gkeCluster `json:"cluster,omitempty"`
}

type updateClusterReq struct {
	Update *clusterUpdate `json:"update,omitempty"`
}

type clusterUpdate struct {
	DesiredNodeVersion       string            `json:"desiredNodeVersion,omitempty"`
	DesiredNodePoolID        string            `json:"desiredNodePoolId,omitempty"`
	DesiredMasterVersion     string            `json:"desiredMasterVersion,omitempty"`
	DesiredLoggingService    string            `json:"desiredLoggingService,omitempty"`
	DesiredMonitoringService string            `json:"desiredMonitoringService,omitempty"`
	DesiredResourceLabels    map[string]string `json:"desiredResourceLabels,omitempty"`
	DesiredLocations         []string          `json:"desiredLocations,omitempty"`

	DesiredReleaseChannel                 *gke.ReleaseChannel                 `json:"desiredReleaseChannel,omitempty"`
	DesiredMasterAuthorizedNetworksConfig *gke.MasterAuthorizedNetworksConfig `json:"desiredMasterAuthorizedNetworksConfig,omitempty"`
	DesiredWorkloadIdentityConfig         *gke.WorkloadIdentityConfig         `json:"desiredWorkloadIdentityConfig,omitempty"`
	DesiredAddonsConfig                   map[string]json.RawMessage          `json:"desiredAddonsConfig,omitempty"`
	DesiredControlPlaneEndpointsConfig    json.RawMessage                     `json:"desiredControlPlaneEndpointsConfig,omitempty"`

	DesiredImageType           string              `json:"desiredImageType,omitempty"`
	DesiredImage               string              `json:"desiredImage,omitempty"`
	DesiredImageProject        string              `json:"desiredImageProject,omitempty"`
	DesiredNodePoolAutoscaling *gkeAutoscaling     `json:"desiredNodePoolAutoscaling,omitempty"`
	RemovedPodRanges           *gkePodRangesConfig `json:"removedAdditionalPodRangesConfig,omitempty"`

	// Patches are the members stored as sent (see clusterUpdateFields).
	Patches []gke.FieldPatch `json:"-"`
}

type clusterUpdateAlias clusterUpdate

// UnmarshalJSON also collects the members stored as sent.
func (u *clusterUpdate) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*clusterUpdateAlias)(u)); err != nil {
		return err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}

	u.Patches = clusterPatches(raw)

	return nil
}

// gkePodRangesConfig mirrors container/v1.AdditionalPodRangesConfig.
type gkePodRangesConfig struct {
	PodRangeNames []string `json:"podRangeNames,omitempty"`
}

type setLoggingReq struct {
	LoggingService string `json:"loggingService,omitempty"`
}

type setMonitoringReq struct {
	MonitoringService string `json:"monitoringService,omitempty"`
}

type setMasterAuthReq struct {
	Action string `json:"action,omitempty"`
	Update *struct {
		Username string `json:"username,omitempty"`
		Password string `json:"password,omitempty"`
	} `json:"update,omitempty"`
}

type setLegacyAbacReq struct {
	Enabled bool `json:"enabled,omitempty"`
}

type setNetworkPolicyReq struct {
	NetworkPolicy *gke.NetworkPolicy `json:"networkPolicy,omitempty"`
}

type setMaintenancePolicyReq struct {
	MaintenancePolicy json.RawMessage `json:"maintenancePolicy,omitempty"`
}

type updateMasterReq struct {
	MasterVersion string `json:"masterVersion,omitempty"`
}

type setAddonsReq struct {
	AddonsConfig map[string]json.RawMessage `json:"addonsConfig,omitempty"`
}

type setLocationsReq struct {
	Locations []string `json:"locations,omitempty"`
}

type setLabelsReq struct {
	ResourceLabels   map[string]string `json:"resourceLabels,omitempty"`
	LabelFingerprint string            `json:"labelFingerprint,omitempty"`
}

type createNodePoolReq struct {
	NodePool *gkeNodePool `json:"nodePool,omitempty"`
}

type updateNodePoolReq struct {
	Taints         *gkeNodeTaints  `json:"taints,omitempty"`
	Labels         *gkeNodeLabels  `json:"labels,omitempty"`
	ResourceLabels json.RawMessage `json:"resourceLabels,omitempty"`

	NodeVersion     string               `json:"nodeVersion,omitempty"`
	MachineType     string               `json:"machineType,omitempty"`
	ImageType       string               `json:"imageType,omitempty"`
	Image           string               `json:"image,omitempty"`
	ImageProject    string               `json:"imageProject,omitempty"`
	DiskSizeGb      flexInt64            `json:"diskSizeGb,omitempty"`
	Tags            *gkeNetworkTags      `json:"tags,omitempty"`
	Locations       []string             `json:"locations,omitempty"`
	UpgradeSettings *gke.UpgradeSettings `json:"upgradeSettings,omitempty"`

	// raw is the whole request, for the blocks stored as sent.
	raw map[string]json.RawMessage
}

type updateNodePoolAlias updateNodePoolReq

// UnmarshalJSON keeps the whole request beside the typed members.
func (u *updateNodePoolReq) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*updateNodePoolAlias)(u)); err != nil {
		return err
	}

	return json.Unmarshal(b, &u.raw)
}

// The UpdateNodePoolRequest members stored as sent, by where they live on the
// NodePool resource.
var (
	nodeConfigUpdateKeys = []string{ //nolint:gochecknoglobals // read-only table.
		"accelerators", "bootDisk", "confidentialNodes", "consolidationDelay", "containerdConfig", "diskType",
		"fastSocket", "flexStart", "gcfsConfig", "gvnic", "kubeletConfig", "linuxNodeConfig", "loggingConfig",
		"maxRunDuration", "resourceManagerTags", "storagePools", "taintConfig", "windowsNodeConfig",
		"workloadMetadataConfig",
	}
	nodePoolUpdateKeys = []string{"maintenancePolicy", nodeDrainConfigKey, queuedProvisioningKey} //nolint:gochecknoglobals // read-only table.
)

const (
	resourceLabelsKey    = "resourceLabels"
	nodeNetworkConfigKey = "nodeNetworkConfig"
)

// gkeNodeTaints mirrors container/v1.NodeTaints.
type gkeNodeTaints struct {
	Taints []gke.NodeTaint `json:"taints,omitempty"`
}

// gkeNodeLabels mirrors container/v1.NodeLabels.
type gkeNodeLabels struct {
	Labels map[string]string `json:"labels,omitempty"`
}

// pick returns the request members named in keys.
func (u *updateNodePoolReq) pick(keys []string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}

	for _, k := range keys {
		if v, ok := u.raw[k]; ok {
			out[k] = v
		}
	}

	return out
}

// nodeConfigExtra gathers the node_config blocks the update replaces.
func (u *updateNodePoolReq) nodeConfigExtra() map[string]json.RawMessage {
	out := u.pick(nodeConfigUpdateKeys)

	if labels := unwrapLabels(u.ResourceLabels); len(labels) > 0 {
		out[resourceLabelsKey] = labels
	}

	if u.Taints != nil {
		// NodeTaint is plain strings, so encoding cannot fail.
		out["taints"], _ = json.Marshal(append([]gke.NodeTaint{}, u.Taints.Taints...))
	}

	return out
}

// nodeImage is the nodeImageConfig a custom image update sets.
func (u *updateNodePoolReq) nodeImage() json.RawMessage {
	return nodeImageConfig(u.Image, u.ImageProject)
}

func nodeImageConfig(image, project string) json.RawMessage {
	if image == "" && project == "" {
		return nil
	}

	// Two strings, so encoding cannot fail.
	raw, _ := json.Marshal(struct {
		Image        string `json:"image,omitempty"`
		ImageProject string `json:"imageProject,omitempty"`
	}{image, project})

	return raw
}

// unwrapLabels turns the ResourceLabels wrapper {"labels":{...}} into the bare
// map node_config.resourceLabels holds.
func unwrapLabels(raw json.RawMessage) json.RawMessage {
	var w map[string]json.RawMessage
	if json.Unmarshal(raw, &w) != nil {
		return nil
	}

	if labels, ok := w["labels"]; ok {
		return labels
	}

	return json.RawMessage(`{}`)
}

// gkeNetworkTags mirrors container/v1.NetworkTags.
type gkeNetworkTags struct {
	Tags []string `json:"tags,omitempty"`
}

type setNodePoolSizeReq struct {
	NodeCount int64 `json:"nodeCount,omitempty"`
}

type setNodePoolAutoscalingReq struct {
	Autoscaling *gkeAutoscaling `json:"autoscaling,omitempty"`
}

type setNodePoolManagementReq struct {
	Management *gkeNodeManagement `json:"management,omitempty"`
}

type listClustersResp struct {
	Clusters []gkeCluster `json:"clusters"`
}

type listNodePoolsResp struct {
	NodePools []gkeNodePool `json:"nodePools"`
}

type listOperationsResp struct {
	Operations []gkeOperation `json:"operations"`
}

type gkeOperation struct {
	Name          string `json:"name,omitempty"`
	OperationType string `json:"operationType,omitempty"`
	Status        string `json:"status,omitempty"`
	Location      string `json:"location,omitempty"`
	Zone          string `json:"zone,omitempty"`
	TargetLink    string `json:"targetLink,omitempty"`
	StartTime     string `json:"startTime,omitempty"`
	EndTime       string `json:"endTime,omitempty"`
	SelfLink      string `json:"selfLink,omitempty"`

	Error *gkeStatus `json:"error,omitempty"`
}

// gkeStatus mirrors container/v1.Status, the error of a failed operation.
type gkeStatus struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// gkeServerConfig mirrors container/v1.ServerConfig for getServerConfig.
type gkeServerConfig struct {
	DefaultClusterVersion string   `json:"defaultClusterVersion,omitempty"`
	ValidMasterVersions   []string `json:"validMasterVersions,omitempty"`
	ValidNodeVersions     []string `json:"validNodeVersions,omitempty"`
	DefaultImageType      string   `json:"defaultImageType,omitempty"`
	ValidImageTypes       []string `json:"validImageTypes,omitempty"`

	Channels []gkeReleaseChannelConfig `json:"channels,omitempty"`
}

// gkeReleaseChannelConfig mirrors container/v1.ReleaseChannelConfig.
type gkeReleaseChannelConfig struct {
	Channel        string   `json:"channel,omitempty"`
	DefaultVersion string   `json:"defaultVersion,omitempty"`
	ValidVersions  []string `json:"validVersions,omitempty"`
}

// apiRef names the project and API version (v1 or v1beta1) the links in a
// response are built from.
type apiRef struct {
	project string
	version string
}

// base is the container-API host+version prefix real GKE stamps onto every
// selfLink/targetLink it returns.
func (a apiRef) base() string {
	v := a.version
	if v == "" {
		v = versionV1
	}

	return "https://container.googleapis.com/" + v + "/projects/" + a.project + "/"
}

// int64Ptr wraps v so the wire shape emits it explicitly, including a genuine
// 0 node count, which a bare int64 with omitempty would silently drop.
func int64Ptr(v int64) *int64 { return &v }

// toClusterResource converts a provider Cluster into the wire shape. The
// endpoint argument is what the Mock reported via Endpoint(location, name),
// either the in-memory K8s data-plane URL when a data plane is wired, or the
// cluster's synthesized control-plane IP.
func toClusterResource(
	c *gke.Cluster, ref apiRef, endpoint string, pools []gke.NodePool, igmURLsFor func(np *gke.NodePool) []string,
) gkeCluster {
	// A pool's node count is per zone; the cluster reports the total.
	var currentNodes int64
	for i := range pools {
		currentNodes += pools[i].NodeCount * int64(len(pools[i].Zones()))
	}

	out := gkeCluster{
		Name:              c.Name,
		ID:                c.ID,
		Description:       c.Description,
		Location:          c.Location,
		Zone:              c.Location,
		Network:           c.Network,
		Subnetwork:        c.Subnetwork,
		InitialNodeCount:  int64Ptr(c.InitialNodeCount),
		NodeConfig:        clusterNodeConfig(c),
		CurrentNodeCount:  currentNodes,
		LoggingService:    c.LoggingService,
		MonitoringService: c.MonitoringService,
		ResourceLabels:    c.ResourceLabels,
		LabelFingerprint:  c.LabelFingerprint,
		NodeIpv4CIDRSize:  c.NodeIPv4CIDRSize,
		ClusterIpv4Cidr:   c.ClusterIPv4CIDR,
		ServicesIpv4Cidr:  c.ServicesIPv4CIDR,
		Endpoint:          endpoint,
		MasterAuth: &gkeMasterAuth{
			Username: c.MasterUsername,
			// Advertise the real shared CA the data plane is served with, so
			// gcloud/client-go can validate the endpoint (the previous dummy
			// blob failed to parse and broke the TLS handshake).
			ClusterCaCertificate: k8spki.CertificatePEM(),
		},
		Status:           c.Status,
		CurrentMasterVer: versionOr(c.MasterVersion),
		CurrentNodeVer:   versionOr(c.NodeVersion),
		SelfLink:         ref.base() + "locations/" + c.Location + "/clusters/" + c.Name,
		Etag:             c.Etag,
		Locations:        clusterLocations(c),
		CreateTime:       c.CreatedAt.Format("2006-01-02T15:04:05.000Z"),
		LegacyAbac:       &gkeLegacyAbac{Enabled: c.LegacyAbacEnabled},
		NetworkConfig:    &gkeNetworkConfig{Network: c.Network, Subnetwork: c.Subnetwork, Extra: c.NetworkConfigExtra},

		IPAllocationPolicy:             c.IPAllocationPolicy,
		PrivateClusterConfig:           c.PrivateClusterConfig,
		ReleaseChannel:                 c.ReleaseChannel,
		WorkloadIdentityConfig:         c.WorkloadIdentityConfig,
		Autopilot:                      c.Autopilot,
		MasterAuthorizedNetworksConfig: c.MasterAuthorizedNetworksConfig,
		AddonsConfig:                   c.AddonsConfig,
		Extra:                          c.Extra,
	}

	for i := range pools {
		out.NodePools = append(out.NodePools, toNodePoolResource(&pools[i], ref, igmURLsFor(&pools[i])))
	}

	return out
}

// clusterNodeConfig maps the cluster's frozen default-pool node config to the
// wire shape. Real GKE always returns cluster.nodeConfig; the Terraform google
// provider force-replaces a cluster whose read is missing it. A cluster with no
// stored config (e.g. restored from a pre-field snapshot) emits no nodeConfig.
func clusterNodeConfig(c *gke.Cluster) *gkeNodeConfig {
	nc := c.NodeConfig
	if nc.MachineType == "" && nc.DiskSizeGB == 0 && len(nc.OauthScopes) == 0 &&
		nc.ImageType == "" && nc.ServiceAccount == "" && len(nc.Labels) == 0 &&
		len(nc.Tags) == 0 && len(nc.Metadata) == 0 && len(nc.Extra) == 0 {
		return nil
	}

	return &gkeNodeConfig{
		MachineType:    nc.MachineType,
		DiskSizeGb:     nc.DiskSizeGB,
		OauthScopes:    nc.OauthScopes,
		Labels:         nc.Labels,
		ImageType:      nc.ImageType,
		Tags:           nc.Tags,
		Metadata:       nc.Metadata,
		ServiceAccount: nc.ServiceAccount,
		Extra:          nc.Extra,
	}
}

// versionOr returns the cluster's applied version, falling back to the stub
// version when none was set (i.e. no upgrade has been requested yet).
func versionOr(v string) string {
	if v == "" {
		return gke.StubMasterVer
	}

	return v
}

func toNodePoolResource(np *gke.NodePool, ref apiRef, igmUrls []string) gkeNodePool {
	out := gkeNodePool{
		InstanceGroupUrls: igmUrls,
		Name:              np.Name,
		Version:           np.Version,
		InitialNodeCount:  int64Ptr(np.NodeCount),
		Config: &gkeNodeConfig{
			MachineType:    np.MachineType,
			DiskSizeGb:     np.DiskSizeGB,
			OauthScopes:    np.OauthScopes,
			Labels:         np.Labels,
			ImageType:      np.ImageType,
			Tags:           np.Tags,
			Metadata:       np.Metadata,
			ServiceAccount: np.ServiceAccount,
			Extra:          np.NodeConfigExtra,
		},
		Management: &gkeNodeManagement{
			AutoUpgrade: np.AutoUpgrade,
			AutoRepair:  np.AutoRepair,
		},
		Status: np.Status,
		SelfLink: ref.base() + "locations/" + np.Location +
			"/clusters/" + np.ClusterName + "/nodePools/" + np.Name,
		Locations:     np.Zones(),
		NetworkConfig: np.NetworkConfig,
		Extra:         np.Extra,
	}

	if np.MaxPodsPerNode > 0 {
		out.MaxPodsConstraint = &gkeMaxPodsConstraint{MaxPodsPerNode: flexInt64(np.MaxPodsPerNode)}
	}

	if np.UpgradeSettings.Strategy != "" {
		out.UpgradeSettings = &np.UpgradeSettings
	}

	// Emit the autoscaling block whenever the pool has it enabled or has been
	// explicitly configured (e.g. disabled via :setAutoscaling), so a client
	// confirming a disable reads {enabled:false} instead of a nil pointer. When
	// disabled, min/max are omitted.
	if np.AutoscalingOn || np.AutoscalingConfigured || np.AutoscalingMin > 0 || np.AutoscalingMax > 0 {
		out.Autoscaling = &gkeAutoscaling{Enabled: np.AutoscalingOn}
		if np.AutoscalingOn {
			out.Autoscaling.MinNodeCount = np.AutoscalingMin
			out.Autoscaling.MaxNodeCount = np.AutoscalingMax
		}
	}

	return out
}

func toOperationResource(op *gke.Operation, ref apiRef) gkeOperation {
	out := gkeOperation{
		Name:          op.Name,
		OperationType: op.OperationType,
		Status:        op.Status,
		Location:      op.Location,
		Zone:          op.Location,
		// op.TargetLink is stored project-relative ("locations/.../clusters/...")
		// so the full link carries the project from the request URL, not the
		// emulator's configured default project.
		TargetLink: ref.base() + op.TargetLink,
		StartTime:  op.StartTime.Format("2006-01-02T15:04:05.000Z"),
		EndTime:    op.EndTime.Format("2006-01-02T15:04:05.000Z"),
		SelfLink:   ref.base() + "locations/" + op.Location + "/operations/" + op.Name,
	}

	if op.ErrorCode != 0 {
		out.Error = &gkeStatus{Code: op.ErrorCode, Message: op.ErrorMessage}
	}

	return out
}

// defaultServerConfig returns the versions getServerConfig advertises. They are
// centered on the emulator's default GKE version so create/upgrade validation
// against these lists succeeds.
func defaultServerConfig() gkeServerConfig {
	versions := gke.ValidVersions()

	channels := make([]gkeReleaseChannelConfig, 0, len(releaseChannels))
	for _, ch := range releaseChannels {
		channels = append(channels, gkeReleaseChannelConfig{
			Channel:        ch,
			DefaultVersion: gke.ChannelDefaultVersion(ch),
			ValidVersions:  gke.ChannelValidVersions(ch),
		})
	}

	return gkeServerConfig{
		Channels:              channels,
		DefaultClusterVersion: gke.StubMasterVer,
		ValidMasterVersions:   versions,
		ValidNodeVersions:     versions,
		DefaultImageType:      "COS_CONTAINERD",
		ValidImageTypes:       gke.ValidImageTypes(),
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, msg string) {
	gcprest.NoteError(w, reason, msg)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": msg,
			"status":  reason,
		},
	})
}

// writeErr maps a CloudEmu canonical error to the matching GKE HTTP status and
// reason. The wire message is cerrors.Message(err): the error's
// human-readable text without the canonical code prefix (e.g. "cluster x not
// found", not "NotFound: cluster x not found"), matching every other GCP
// wire handler, which never leaks the internal error-taxonomy name into the
// message an SDK surfaces to the caller.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", msg)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}

// clusterLocations returns the cluster's node zones, deriving them from its
// location for a cluster stored before locations were tracked.
func clusterLocations(c *gke.Cluster) []string {
	if len(c.Locations) > 0 {
		return c.Locations
	}

	return gke.DefaultLocations(c.Location)
}
