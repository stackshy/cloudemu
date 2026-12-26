package vpc

import "encoding/json"

// GCP Compute Engine networking REST shapes.

// jsonNull is the raw form of a field that a body sets to null.
const jsonNull = "null"

// networkRoutingConfig is GCP's routingConfig block; only routingMode
// (REGIONAL|GLOBAL) is modeled.
type networkRoutingConfig struct {
	RoutingMode string `json:"routingMode,omitempty"`
}

// defaultFwPolicyOrder is GCP's default networkFirewallPolicyEnforcementOrder
// for a new network. networks.get always returns this field, so the emulator
// must too, else Terraform's google_compute_network (which defaults the
// attribute to this value) shows a perpetual diff wanting to set it.
const (
	defaultFwPolicyOrder = "AFTER_CLASSIC_FIREWALL"
	beforeFwPolicyOrder  = "BEFORE_CLASSIC_FIREWALL"
)

type networkRequest struct {
	Name                                  string                `json:"name"`
	Description                           *string               `json:"description,omitempty"`
	IPv4Range                             string                `json:"IPv4Range,omitempty"`
	AutoCreateSubnetworks                 *bool                 `json:"autoCreateSubnetworks,omitempty"`
	RoutingConfig                         *networkRoutingConfig `json:"routingConfig,omitempty"`
	Mtu                                   int32                 `json:"mtu,omitempty"`
	NetworkFirewallPolicyEnforcementOrder string                `json:"networkFirewallPolicyEnforcementOrder,omitempty"`
}

type networkResponse struct {
	Kind                                  string                `json:"kind"`
	ID                                    string                `json:"id"`
	Name                                  string                `json:"name"`
	Description                           string                `json:"description,omitempty"`
	SelfLink                              string                `json:"selfLink"`
	IPv4Range                             string                `json:"IPv4Range,omitempty"`
	AutoCreateSubnetworks                 bool                  `json:"autoCreateSubnetworks"`
	RoutingConfig                         *networkRoutingConfig `json:"routingConfig,omitempty"`
	Mtu                                   int32                 `json:"mtu,omitempty"`
	NetworkFirewallPolicyEnforcementOrder string                `json:"networkFirewallPolicyEnforcementOrder,omitempty"`
	CreationTimestamp                     string                `json:"creationTimestamp,omitempty"`
	Subnetworks                           []string              `json:"subnetworks,omitempty"`
	Peerings                              []networkPeering      `json:"peerings,omitempty"`
}

type networkListResponse struct {
	Kind          string            `json:"kind"`
	ID            string            `json:"id"`
	Items         []networkResponse `json:"items"`
	SelfLink      string            `json:"selfLink"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
}

// secondaryRange is one alias IP range on a subnetwork (secondaryIpRanges[]),
// the shape GKE VPC-native pods/services and Terraform secondary_ip_range use.
type secondaryRange struct {
	RangeName   string `json:"rangeName,omitempty"`
	IPCIDRRange string `json:"ipCidrRange,omitempty"`
}

type subnetworkRequest struct {
	Name                  string           `json:"name"`
	Network               string           `json:"network,omitempty"`
	IPCIDRRange           string           `json:"ipCidrRange,omitempty"`
	Region                string           `json:"region,omitempty"`
	Description           string           `json:"description,omitempty"`
	Purpose               string           `json:"purpose,omitempty"`
	StackType             string           `json:"stackType,omitempty"`
	PrivateIPGoogleAccess *bool            `json:"privateIpGoogleAccess,omitempty"`
	SecondaryIPRanges     []secondaryRange `json:"secondaryIpRanges,omitempty"`
	Role                  string           `json:"role,omitempty"`
	EnableFlowLogs        *bool            `json:"enableFlowLogs,omitempty"`
	// LogConfig stays raw so a patch can tell an omitted setting from a null one.
	LogConfig json.RawMessage `json:"logConfig,omitempty"`
	// Fingerprint is the concurrency token a caller echoes back on patch; GCP
	// rejects a patch whose fingerprint no longer matches the live resource.
	Fingerprint string `json:"fingerprint,omitempty"`
	// flowLogs is the flow log settings to store, as JSON, set by checkFlowLogs.
	// It is empty when the body has none or clears them.
	flowLogs string
}

type subnetworkResponse struct {
	Kind                  string           `json:"kind"`
	ID                    string           `json:"id"`
	Name                  string           `json:"name"`
	Network               string           `json:"network,omitempty"`
	IPCIDRRange           string           `json:"ipCidrRange,omitempty"`
	Region                string           `json:"region,omitempty"`
	SelfLink              string           `json:"selfLink"`
	Description           string           `json:"description,omitempty"`
	GatewayAddress        string           `json:"gatewayAddress,omitempty"`
	Purpose               string           `json:"purpose,omitempty"`
	StackType             string           `json:"stackType,omitempty"`
	PrivateIPGoogleAccess bool             `json:"privateIpGoogleAccess"`
	SecondaryIPRanges     []secondaryRange `json:"secondaryIpRanges,omitempty"`
	Role                  string           `json:"role,omitempty"`
	EnableFlowLogs        *bool            `json:"enableFlowLogs,omitempty"`
	LogConfig             *subnetLogConfig `json:"logConfig,omitempty"`
	Fingerprint           string           `json:"fingerprint,omitempty"`
	CreationTimestamp     string           `json:"creationTimestamp,omitempty"`
}

// setPrivateIPGoogleAccessRequest is the subnetworks.setPrivateIpGoogleAccess
// body (SubnetworksSetPrivateIpGoogleAccessRequest).
type setPrivateIPGoogleAccessRequest struct {
	PrivateIPGoogleAccess bool `json:"privateIpGoogleAccess"`
}

// expandIPCIDRRequest is the subnetworks.expandIpCidrRange body
// (SubnetworksExpandIpCidrRangeRequest): the new, broader primary range.
type expandIPCIDRRequest struct {
	IPCIDRRange string `json:"ipCidrRange"`
}

// scopedWarning is the warning GCP stamps on an empty aggregatedList scope
// bucket (code NO_RESULTS_ON_PAGE).
type scopedWarning struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// subnetworksScopedList is one scope bucket of a subnetworkAggregatedList.
type subnetworksScopedList struct {
	Subnetworks []subnetworkResponse `json:"subnetworks,omitempty"`
	Warning     *scopedWarning       `json:"warning,omitempty"`
}

type subnetworkAggregatedListResponse struct {
	Kind          string                           `json:"kind"`
	ID            string                           `json:"id"`
	Items         map[string]subnetworksScopedList `json:"items"`
	SelfLink      string                           `json:"selfLink"`
	NextPageToken string                           `json:"nextPageToken,omitempty"`
}

// addressesScopedList is one scope bucket of an addressAggregatedList. Address
// bodies are stored verbatim, so they stay raw here.
type addressesScopedList struct {
	Addresses []json.RawMessage `json:"addresses,omitempty"`
	Warning   *scopedWarning    `json:"warning,omitempty"`
}

// rawListResponse is the list envelope for collections whose bodies are
// stored verbatim (addresses, routes, routers).
type rawListResponse struct {
	Kind          string            `json:"kind"`
	ID            string            `json:"id,omitempty"`
	Items         []json.RawMessage `json:"items"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
	SelfLink      string            `json:"selfLink,omitempty"`
}

type addressAggregatedListResponse struct {
	Kind          string                         `json:"kind"`
	ID            string                         `json:"id"`
	Items         map[string]addressesScopedList `json:"items"`
	SelfLink      string                         `json:"selfLink"`
	NextPageToken string                         `json:"nextPageToken,omitempty"`
}

type subnetworkListResponse struct {
	Kind          string               `json:"kind"`
	ID            string               `json:"id"`
	Items         []subnetworkResponse `json:"items"`
	SelfLink      string               `json:"selfLink"`
	NextPageToken string               `json:"nextPageToken,omitempty"`
}

type firewallRequest struct {
	Name                  string             `json:"name"`
	Network               string             `json:"network,omitempty"`
	Description           *string            `json:"description,omitempty"`
	Priority              *int               `json:"priority,omitempty"`
	Direction             string             `json:"direction,omitempty"`
	Allowed               []firewallRule     `json:"allowed,omitempty"`
	Denied                []firewallRule     `json:"denied,omitempty"`
	SourceRanges          []string           `json:"sourceRanges,omitempty"`
	DestinationRanges     []string           `json:"destinationRanges,omitempty"`
	SourceTags            []string           `json:"sourceTags,omitempty"`
	TargetTags            []string           `json:"targetTags,omitempty"`
	SourceServiceAccounts []string           `json:"sourceServiceAccounts,omitempty"`
	TargetServiceAccounts []string           `json:"targetServiceAccounts,omitempty"`
	LogConfig             *firewallLogConfig `json:"logConfig,omitempty"`
	Disabled              *bool              `json:"disabled,omitempty"`
	// nulls holds the names of the fields the body sets to null, which a merge
	// patch clears. The typed fields cannot tell null from absent.
	nulls map[string]bool
}

// UnmarshalJSON decodes a firewall body and records its null fields.
func (f *firewallRequest) UnmarshalJSON(b []byte) error {
	type plain firewallRequest

	if err := json.Unmarshal(b, (*plain)(f)); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}

	f.nulls = map[string]bool{}

	for name, raw := range fields {
		if string(raw) == jsonNull {
			f.nulls[name] = true
		}
	}

	return nil
}

type firewallRule struct {
	IPProtocol string   `json:"IPProtocol"`
	Ports      []string `json:"ports,omitempty"`
}

// firewallLogConfig mirrors GCP's firewall logConfig block.
type firewallLogConfig struct {
	Enable   bool   `json:"enable"`
	Metadata string `json:"metadata,omitempty"`
}

type firewallResponse struct {
	Kind                  string             `json:"kind"`
	ID                    string             `json:"id"`
	Name                  string             `json:"name"`
	Network               string             `json:"network,omitempty"`
	Description           string             `json:"description,omitempty"`
	Priority              int                `json:"priority"`
	Direction             string             `json:"direction,omitempty"`
	Allowed               []firewallRule     `json:"allowed,omitempty"`
	Denied                []firewallRule     `json:"denied,omitempty"`
	SourceRanges          []string           `json:"sourceRanges,omitempty"`
	DestinationRanges     []string           `json:"destinationRanges,omitempty"`
	SourceTags            []string           `json:"sourceTags,omitempty"`
	TargetTags            []string           `json:"targetTags,omitempty"`
	SourceServiceAccounts []string           `json:"sourceServiceAccounts,omitempty"`
	TargetServiceAccounts []string           `json:"targetServiceAccounts,omitempty"`
	LogConfig             *firewallLogConfig `json:"logConfig,omitempty"`
	Disabled              *bool              `json:"disabled,omitempty"`
	SelfLink              string             `json:"selfLink"`
	CreationTimestamp     string             `json:"creationTimestamp,omitempty"`
}

type firewallListResponse struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []firewallResponse `json:"items"`
	SelfLink      string             `json:"selfLink"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}
