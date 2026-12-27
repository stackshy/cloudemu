package gke

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Release channel names accepted by cluster.releaseChannel.channel.
const (
	ChannelUnspecified = "UNSPECIFIED"
	ChannelRapid       = "RAPID"
	ChannelRegular     = "REGULAR"
	ChannelStable      = "STABLE"
	ChannelExtended    = "EXTENDED"
)

// validVersions lists the master/node versions the emulator offers, newest
// first. getServerConfig advertises them and create validates against them.
const (
	versionNewest   = "1.31.1-gke.0"
	versionRapid    = "1.31.0-gke.0"
	versionStable   = "1.29.0-gke.0"
	versionExtended = "1.28.0-gke.0"
)

//nolint:gochecknoglobals // read-only table.
var validVersions = []string{versionNewest, versionRapid, StubMasterVer, versionStable, versionExtended}

// channelDefaults maps a release channel to the version a cluster created on it
// receives when the request names none.
var channelDefaults = map[string]string{ //nolint:gochecknoglobals // read-only table.
	ChannelRapid:    versionRapid,
	ChannelRegular:  StubMasterVer,
	ChannelStable:   versionStable,
	ChannelExtended: versionExtended,
}

var patchVersionRE = regexp.MustCompile(`^1\.(2[89]|[3-9]\d)\.(0|[1-9]\d*)-gke\.(0|[1-9]\d*)$`)

// ValidVersions returns the versions getServerConfig advertises, newest first.
func ValidVersions() []string { return append([]string(nil), validVersions...) }

// channelVersions lists the versions each release channel offers, newest first.
var channelVersions = map[string][]string{ //nolint:gochecknoglobals // read-only table.
	ChannelRapid:    {versionNewest, versionRapid, StubMasterVer},
	ChannelRegular:  {versionRapid, StubMasterVer, versionStable},
	ChannelStable:   {StubMasterVer, versionStable, versionExtended},
	ChannelExtended: {versionStable, versionExtended},
}

// validImageTypes are the node image types getServerConfig advertises.
var validImageTypes = []string{ //nolint:gochecknoglobals // read-only table.
	"COS_CONTAINERD", "UBUNTU_CONTAINERD", "WINDOWS_LTSC_CONTAINERD", "WINDOWS_SAC_CONTAINERD",
}

// ChannelValidVersions returns the versions a release channel offers.
func ChannelValidVersions(channel string) []string {
	return append([]string(nil), channelVersions[channel]...)
}

// ValidImageTypes returns the node image types getServerConfig advertises.
func ValidImageTypes() []string { return append([]string(nil), validImageTypes...) }

// ChannelDefaultVersion returns the default version of a release channel.
func ChannelDefaultVersion(channel string) string { return channelDefaults[channel] }

// IPAllocationPolicy mirrors container/v1.IPAllocationPolicy.
type IPAllocationPolicy struct {
	UseIPAliases               bool            `json:"useIpAliases,omitempty"`
	UseRoutes                  bool            `json:"useRoutes,omitempty"`
	CreateSubnetwork           bool            `json:"createSubnetwork,omitempty"`
	SubnetworkName             string          `json:"subnetworkName,omitempty"`
	ClusterSecondaryRangeName  string          `json:"clusterSecondaryRangeName,omitempty"`
	ServicesSecondaryRangeName string          `json:"servicesSecondaryRangeName,omitempty"`
	ClusterIPv4CIDRBlock       string          `json:"clusterIpv4CidrBlock,omitempty"`
	ServicesIPv4CIDRBlock      string          `json:"servicesIpv4CidrBlock,omitempty"`
	ClusterIPv4CIDR            string          `json:"clusterIpv4Cidr,omitempty"`
	ServicesIPv4CIDR           string          `json:"servicesIpv4Cidr,omitempty"`
	NodeIPv4CIDRBlock          string          `json:"nodeIpv4CidrBlock,omitempty"`
	NodeIPv4CIDR               string          `json:"nodeIpv4Cidr,omitempty"`
	StackType                  string          `json:"stackType,omitempty"`
	IPv6AccessType             string          `json:"ipv6AccessType,omitempty"`
	PodCIDROverprovisionConfig json.RawMessage `json:"podCidrOverprovisionConfig,omitempty"`
	AdditionalPodRangesConfig  json.RawMessage `json:"additionalPodRangesConfig,omitempty"`
	AdditionalIPRangesConfigs  json.RawMessage `json:"additionalIpRangesConfigs,omitempty"`
	AutoIpamConfig             json.RawMessage `json:"autoIpamConfig,omitempty"`
	NetworkTierConfig          json.RawMessage `json:"networkTierConfig,omitempty"`
}

// PrivateClusterConfig mirrors container/v1.PrivateClusterConfig. PrivateEndpoint,
// PublicEndpoint and PeeringName are server-computed.
type PrivateClusterConfig struct {
	EnablePrivateNodes       bool            `json:"enablePrivateNodes,omitempty"`
	EnablePrivateEndpoint    bool            `json:"enablePrivateEndpoint,omitempty"`
	MasterIPv4CIDRBlock      string          `json:"masterIpv4CidrBlock,omitempty"`
	PrivateEndpoint          string          `json:"privateEndpoint,omitempty"`
	PublicEndpoint           string          `json:"publicEndpoint,omitempty"`
	PeeringName              string          `json:"peeringName,omitempty"`
	MasterGlobalAccessConfig json.RawMessage `json:"masterGlobalAccessConfig,omitempty"`
	PrivateEndpointSubnet    string          `json:"privateEndpointSubnetwork,omitempty"`
}

// ReleaseChannel mirrors container/v1.ReleaseChannel.
type ReleaseChannel struct {
	Channel string `json:"channel,omitempty"`
}

// WorkloadIdentityConfig mirrors container/v1.WorkloadIdentityConfig.
type WorkloadIdentityConfig struct {
	WorkloadPool string `json:"workloadPool,omitempty"`
}

// Autopilot mirrors container/v1.Autopilot.
type Autopilot struct {
	Enabled                   bool            `json:"enabled"`
	WorkloadPolicyConfig      json.RawMessage `json:"workloadPolicyConfig,omitempty"`
	ClusterPolicyConfig       json.RawMessage `json:"clusterPolicyConfig,omitempty"`
	PrivilegedAdmissionConfig json.RawMessage `json:"privilegedAdmissionConfig,omitempty"`
}

// MasterAuthorizedNetworksConfig mirrors container/v1.MasterAuthorizedNetworksConfig.
type MasterAuthorizedNetworksConfig struct {
	Enabled                     bool            `json:"enabled"`
	CIDRBlocks                  []CIDRBlock     `json:"cidrBlocks,omitempty"`
	GCPPublicCIDRsAccessEnabled *bool           `json:"gcpPublicCidrsAccessEnabled,omitempty"`
	PrivateEndpointEnforcement  json.RawMessage `json:"privateEndpointEnforcementEnabled,omitempty"`
}

// CIDRBlock mirrors container/v1.CidrBlock.
type CIDRBlock struct {
	CIDRBlock   string `json:"cidrBlock,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// ClusterFeatures groups the cluster-level blocks a create request may carry
// and an update may change. Nil means the request omitted the block.
type ClusterFeatures struct {
	IPAllocationPolicy             *IPAllocationPolicy
	PrivateClusterConfig           *PrivateClusterConfig
	ReleaseChannel                 *ReleaseChannel
	WorkloadIdentityConfig         *WorkloadIdentityConfig
	Autopilot                      *Autopilot
	MasterAuthorizedNetworksConfig *MasterAuthorizedNetworksConfig
	// AddonsConfig is keyed by addon name (httpLoadBalancing, ...), each value
	// the raw addon object.
	AddonsConfig map[string]json.RawMessage
	// NetworkConfig carries the requested networkConfig sub-fields except the
	// computed network/subnetwork.
	NetworkConfig map[string]json.RawMessage
	// Extra holds other top-level cluster blocks round-tripped verbatim.
	Extra map[string]json.RawMessage
}

// defaultAddons are the addons real GKE reports on a fresh cluster.
func defaultAddons() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"httpLoadBalancing":                json.RawMessage(`{}`),
		"horizontalPodAutoscaling":         json.RawMessage(`{}`),
		"networkPolicyConfig":              json.RawMessage(`{"disabled":true}`),
		"gcePersistentDiskCsiDriverConfig": json.RawMessage(`{"enabled":true}`),
	}
}

func mergeAddons(base, over map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage)
	for k, v := range base {
		out[k] = v
	}

	for k, v := range over {
		out[k] = v
	}

	return out
}

// offeredVersions returns the versions a cluster on channel may run: the
// channel's own list, or every offered version when it has no channel.
func offeredVersions(channel string) []string {
	if v := channelVersions[channel]; len(v) > 0 {
		return v
	}

	return validVersions
}

// resolveVersion maps a requested version (exact, a prefix such as "1.30",
// "latest", or empty/"-") to a concrete version offered in channel, as GKE does
// for initialClusterVersion and desiredMasterVersion. Empty and "-" pick the
// channel default; "latest" picks the highest version the channel offers.
func resolveVersion(requested, channel string) (string, error) {
	offered := offeredVersions(channel)

	switch requested {
	case "", "-":
		if v := channelDefaults[channel]; v != "" {
			return v, nil
		}

		return StubMasterVer, nil
	case "latest":
		return offered[0], nil
	}

	if v, ok := matchOffered(offered, requested); ok {
		return v, nil
	}

	// Without a channel, any real-shaped GKE patch version (1.31.4-gke.1256000)
	// is accepted as given.
	if len(channelVersions[channel]) == 0 && patchVersionRE.MatchString(requested) {
		return requested, nil
	}

	if len(channelVersions[channel]) > 0 {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"Master version %q is unsupported in release channel %q.", requested, channel)
	}

	return "", cerrors.Newf(cerrors.InvalidArgument, "Master version %q is unsupported.", requested)
}

// matchOffered finds the highest offered version matching requested exactly or
// as a "1.X" / "1.X.Y" prefix alias.
func matchOffered(offered []string, requested string) (string, bool) {
	for _, v := range offered {
		if v == requested || strings.HasPrefix(v, requested+".") || strings.HasPrefix(v, requested+"-") {
			return v, true
		}
	}

	return "", false
}

// versionKey splits "1.30.2-gke.5" into numeric parts for ordering.
func versionKey(v string) [4]int {
	var out [4]int

	core, gke, _ := strings.Cut(v, "-gke.")

	parts := strings.Split(core, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}

	out[3], _ = strconv.Atoi(gke)

	return out
}

// compareVersions orders two GKE versions: negative when a is older than b.
func compareVersions(a, b string) int {
	ka, kb := versionKey(a), versionKey(b)
	for i := range ka {
		if ka[i] != kb[i] {
			return ka[i] - kb[i]
		}
	}

	return 0
}

// resolveMasterTarget resolves a desired master version for a cluster currently
// at current on channel. "-" never goes below current (the cluster keeps its
// version when the default is older); an explicit older version is rejected, as
// GKE does not downgrade a control plane.
func resolveMasterTarget(requested, channel, current string) (string, error) {
	target, err := resolveVersion(requested, channel)
	if err != nil {
		return "", err
	}

	if compareVersions(target, current) >= 0 {
		return target, nil
	}

	if requested == "-" {
		return current, nil
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"Master cannot be downgraded: requested version %q is older than the current version %q.", target, current)
}

func validChannel(c string) bool {
	switch c {
	case "", ChannelUnspecified, ChannelRapid, ChannelRegular, ChannelStable, ChannelExtended:
		return true
	}

	return false
}

// applyFeatures validates the requested blocks and stores them on the cluster
// with the values GKE computes filled in.
func applyFeatures(c *Cluster, f *ClusterFeatures) error {
	if f == nil {
		return nil
	}

	if f.ReleaseChannel != nil && !validChannel(f.ReleaseChannel.Channel) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid release channel %q.", f.ReleaseChannel.Channel)
	}

	if err := validateControlPlaneAccess(f.MasterAuthorizedNetworksConfig, f.Extra[controlPlaneEndpointsKey]); err != nil {
		return err
	}

	c.ReleaseChannel = f.ReleaseChannel
	c.WorkloadIdentityConfig = f.WorkloadIdentityConfig
	c.Autopilot = f.Autopilot
	c.MasterAuthorizedNetworksConfig = f.MasterAuthorizedNetworksConfig
	c.AddonsConfig = mergeAddons(defaultAddons(), f.AddonsConfig)
	c.NetworkConfigExtra = f.NetworkConfig
	c.Extra = f.Extra

	if c.MasterAuthorizedNetworksConfig == nil {
		syncAuthorizedNetworks(c)
	}

	if err := applyIPAllocation(c, f.IPAllocationPolicy); err != nil {
		return err
	}

	return applyPrivateConfig(c, f.PrivateClusterConfig)
}

func applyIPAllocation(c *Cluster, in *IPAllocationPolicy) error {
	if in == nil {
		return nil
	}

	p := *in

	// A policy that names secondary ranges or asks for a subnetwork is a
	// VPC-native request even when useIpAliases was left off.
	if p.ClusterSecondaryRangeName != "" || p.ServicesSecondaryRangeName != "" || p.CreateSubnetwork ||
		p.ClusterIPv4CIDRBlock != "" || p.ServicesIPv4CIDRBlock != "" {
		p.UseIPAliases = true
	}

	if p.UseIPAliases {
		p.ClusterIPv4CIDRBlock = defaultIfEmpty(p.ClusterIPv4CIDRBlock, defaultIfEmpty(p.ClusterIPv4CIDR, defaultClusterCIDR))
		p.ServicesIPv4CIDRBlock = defaultIfEmpty(p.ServicesIPv4CIDRBlock, defaultIfEmpty(p.ServicesIPv4CIDR, defaultServicesCIDR))
		p.ClusterIPv4CIDR = p.ClusterIPv4CIDRBlock
		p.ServicesIPv4CIDR = p.ServicesIPv4CIDRBlock
		p.StackType = defaultIfEmpty(p.StackType, "IPV4")

		if p.CreateSubnetwork && p.SubnetworkName == "" {
			p.SubnetworkName = "gke-" + c.Name + "-subnet"
		}

		c.ClusterIPv4CIDR = p.ClusterIPv4CIDRBlock
		c.ServicesIPv4CIDR = p.ServicesIPv4CIDRBlock
	}

	c.IPAllocationPolicy = &p

	return nil
}

func applyPrivateConfig(c *Cluster, in *PrivateClusterConfig) error {
	if in == nil {
		return nil
	}

	p := *in

	if p.MasterIPv4CIDRBlock != "" {
		prefix, err := parseMasterCIDR(p.MasterIPv4CIDRBlock)
		if err != nil {
			return err
		}

		// GKE reserves the first usable address of the control-plane range for
		// the private endpoint (base+2 in a /28 peered range).
		p.PrivateEndpoint = prefix.Masked().Addr().Next().Next().String()
	}

	if p.EnablePrivateNodes || p.MasterIPv4CIDRBlock != "" {
		p.PeeringName = "gke-" + c.ID + "-peer"
	}

	if !p.EnablePrivateEndpoint {
		p.PublicEndpoint = c.ControlPlaneIP
	}

	c.PrivateClusterConfig = &p

	return nil
}

const controlPlaneEndpointsKey = "controlPlaneEndpointsConfig"

// syncAuthorizedNetworks mirrors the authorizedNetworksConfig nested in
// controlPlaneEndpointsConfig (the form newer Terraform providers send) into
// the top-level masterAuthorizedNetworksConfig GKE also reports.
func syncAuthorizedNetworks(c *Cluster) {
	if cfg := endpointAuthorizedNetworks(c.Extra[controlPlaneEndpointsKey]); cfg != nil {
		c.MasterAuthorizedNetworksConfig = cfg
	}
}

// endpointAuthorizedNetworks returns the authorizedNetworksConfig nested in a raw
// controlPlaneEndpointsConfig, nil when it carries none.
func endpointAuthorizedNetworks(raw json.RawMessage) *MasterAuthorizedNetworksConfig {
	var cp struct {
		IPEndpointsConfig struct {
			AuthorizedNetworksConfig *MasterAuthorizedNetworksConfig `json:"authorizedNetworksConfig"`
		} `json:"ipEndpointsConfig"`
	}

	if json.Unmarshal(raw, &cp) != nil {
		return nil
	}

	return cp.IPEndpointsConfig.AuthorizedNetworksConfig
}

// setControlPlaneEndpoints replaces the stored controlPlaneEndpointsConfig.
func setControlPlaneEndpoints(c *Cluster, raw json.RawMessage) {
	extra := make(map[string]json.RawMessage)
	for k, v := range c.Extra {
		extra[k] = v
	}

	extra[controlPlaneEndpointsKey] = raw
	c.Extra = extra

	syncAuthorizedNetworks(c)
}

// resolveNodeVersion resolves a desired node version within channel. "-" means
// "match the master", so it is returned as-is for the caller to substitute.
func resolveNodeVersion(requested, channel string) (string, error) {
	if requested == "" || requested == "-" {
		return requested, nil
	}

	v, err := resolveVersion(requested, channel)
	if err != nil {
		return "", cerrors.Newf(cerrors.InvalidArgument, "Node version %q is unsupported.", requested)
	}

	return v, nil
}

// mirrorAuthorizedNetworks writes the top-level masterAuthorizedNetworksConfig
// back into controlPlaneEndpointsConfig.ipEndpointsConfig.authorizedNetworksConfig
// so the two representations stay in sync. It is a no-op when the cluster has no
// controlPlaneEndpointsConfig.
func mirrorAuthorizedNetworks(c *Cluster) {
	raw, ok := c.Extra[controlPlaneEndpointsKey]
	if !ok || c.MasterAuthorizedNetworksConfig == nil {
		return
	}

	var cp map[string]json.RawMessage
	if json.Unmarshal(raw, &cp) != nil {
		return
	}

	var ip map[string]json.RawMessage
	if b := cp["ipEndpointsConfig"]; len(b) > 0 {
		_ = json.Unmarshal(b, &ip)
	}

	if ip == nil {
		ip = map[string]json.RawMessage{}
	}

	an, err := json.Marshal(c.MasterAuthorizedNetworksConfig)
	if err != nil {
		return
	}

	ip["authorizedNetworksConfig"] = an

	ipb, err := json.Marshal(ip)
	if err != nil {
		return
	}

	cp["ipEndpointsConfig"] = ipb

	out, err := json.Marshal(cp)
	if err != nil {
		return
	}

	extra := make(map[string]json.RawMessage, len(c.Extra))
	for k, v := range c.Extra {
		extra[k] = v
	}

	extra[controlPlaneEndpointsKey] = out
	c.Extra = extra
}
