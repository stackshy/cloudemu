package loadbalancer

// GCP Compute Load Balancing REST shapes. Only the subset of fields the
// loadbalancer driver can populate is modeled; the compute SDK ignores unknown
// members on the wire.

// --- backend services (→ driver target groups) ---

// backend is one entry of a backend service's backends[], the instance-group
// or NEG reference plus its balancing knobs. google_compute_backend_service
// sends this on every apply, so it must round-trip.
type backend struct {
	Group          string  `json:"group,omitempty"`
	BalancingMode  string  `json:"balancingMode,omitempty"`
	CapacityScaler float64 `json:"capacityScaler,omitempty"`
	MaxUtilization float64 `json:"maxUtilization,omitempty"`
}

// connectionDraining is the backend service's connection-draining policy.
type connectionDraining struct {
	DrainingTimeoutSec int `json:"drainingTimeoutSec,omitempty"`
}

// cdnPolicy is the subset of a backend service's Cloud CDN policy the emulator
// round-trips verbatim (the full body is preserved as an opaque JSON blob).
type cdnPolicy struct {
	CacheMode  string `json:"cacheMode,omitempty"`
	DefaultTTL int    `json:"defaultTtl,omitempty"`
	ClientTTL  int    `json:"clientTtl,omitempty"`
	MaxTTL     int    `json:"maxTtl,omitempty"`
	// SignedURLKeyNames is output-only: set through add/deleteSignedUrlKey.
	SignedURLKeyNames []string `json:"signedUrlKeyNames,omitempty"`
}

type backendServiceRequest struct {
	Name                string              `json:"name"`
	Description         string              `json:"description,omitempty"`
	Protocol            string              `json:"protocol,omitempty"`
	Port                int                 `json:"port,omitempty"`
	PortName            string              `json:"portName,omitempty"`
	HealthChecks        []string            `json:"healthChecks,omitempty"`
	LoadBalancingScheme string              `json:"loadBalancingScheme,omitempty"`
	SessionAffinity     string              `json:"sessionAffinity,omitempty"`
	TimeoutSec          int                 `json:"timeoutSec,omitempty"`
	Backends            []backend           `json:"backends,omitempty"`
	ConnectionDraining  *connectionDraining `json:"connectionDraining,omitempty"`
	CdnPolicy           *cdnPolicy          `json:"cdnPolicy,omitempty"`
	EnableCDN           *bool               `json:"enableCDN,omitempty"`
	// Fingerprint is the optimistic-concurrency token on patch/update. Insert
	// ignores it, since Terraform may send one in the create body.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Network is immutable (ForceNew in Terraform), so only insert stores it.
	Network string `json:"network,omitempty"`
}

type backendServiceResponse struct {
	Kind                string              `json:"kind"`
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Description         string              `json:"description,omitempty"`
	Protocol            string              `json:"protocol,omitempty"`
	Port                int                 `json:"port,omitempty"`
	PortName            string              `json:"portName,omitempty"`
	HealthChecks        []string            `json:"healthChecks,omitempty"`
	LoadBalancingScheme string              `json:"loadBalancingScheme,omitempty"`
	SessionAffinity     string              `json:"sessionAffinity,omitempty"`
	TimeoutSec          int                 `json:"timeoutSec,omitempty"`
	Backends            []backend           `json:"backends,omitempty"`
	ConnectionDraining  *connectionDraining `json:"connectionDraining,omitempty"`
	CdnPolicy           *cdnPolicy          `json:"cdnPolicy,omitempty"`
	EnableCDN           *bool               `json:"enableCDN,omitempty"`
	Fingerprint         string              `json:"fingerprint,omitempty"`
	CreationTimestamp   string              `json:"creationTimestamp,omitempty"`
	SelfLink            string              `json:"selfLink"`
	Region              string              `json:"region,omitempty"`
	Network             string              `json:"network,omitempty"`
}

// resourceGroupReference is the getHealth request body: the instance-group (or
// NEG) URL whose backends' health is being queried.
type resourceGroupReference struct {
	Group string `json:"group,omitempty"`
}

// healthStatus is one backend instance's health entry in a
// backendServiceGroupHealth response.
type healthStatus struct {
	HealthState string `json:"healthState,omitempty"`
	Instance    string `json:"instance,omitempty"`
	IPAddress   string `json:"ipAddress,omitempty"`
	Port        int    `json:"port,omitempty"`
}

// backendServiceGroupHealth is the compute.backendServices.getHealth response.
type backendServiceGroupHealth struct {
	Kind         string         `json:"kind"`
	HealthStatus []healthStatus `json:"healthStatus,omitempty"`
}

type backendServiceListResponse struct {
	Kind          string           `json:"kind"`
	ID            string           `json:"id"`
	Items         []map[string]any `json:"items"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
	SelfLink      string           `json:"selfLink"`
}

// --- forwarding rules (→ driver load balancers) ---

type forwardingRuleRequest struct {
	Name                string `json:"name"`
	Description         string `json:"description,omitempty"`
	IPAddress           string `json:"IPAddress,omitempty"`
	IPProtocol          string `json:"IPProtocol,omitempty"`
	PortRange           string `json:"portRange,omitempty"`
	Target              string `json:"target,omitempty"`
	BackendService      string `json:"backendService,omitempty"`
	LoadBalancingScheme string `json:"loadBalancingScheme,omitempty"`
	Network             string `json:"network,omitempty"`
	Subnetwork          string `json:"subnetwork,omitempty"`

	AllPorts          *bool             `json:"allPorts,omitempty"`
	Ports             []string          `json:"ports,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	IPVersion         string            `json:"ipVersion,omitempty"`
	NetworkTier       string            `json:"networkTier,omitempty"`
	AllowGlobalAccess *bool             `json:"allowGlobalAccess,omitempty"`
	// IsMirroringCollector marks an internal rule as a packet mirroring
	// collector.
	IsMirroringCollector *bool `json:"isMirroringCollector,omitempty"`
}

type forwardingRuleResponse struct {
	Kind                string `json:"kind"`
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Description         string `json:"description,omitempty"`
	IPAddress           string `json:"IPAddress,omitempty"`
	IPProtocol          string `json:"IPProtocol,omitempty"`
	PortRange           string `json:"portRange,omitempty"`
	Target              string `json:"target,omitempty"`
	BackendService      string `json:"backendService,omitempty"`
	LoadBalancingScheme string `json:"loadBalancingScheme,omitempty"`
	Network             string `json:"network,omitempty"`
	Subnetwork          string `json:"subnetwork,omitempty"`
	PscConnectionStatus string `json:"pscConnectionStatus,omitempty"`
	PscConnectionID     string `json:"pscConnectionId,omitempty"`
	CreationTimestamp   string `json:"creationTimestamp,omitempty"`
	SelfLink            string `json:"selfLink"`

	Region            string            `json:"region,omitempty"`
	AllPorts          *bool             `json:"allPorts,omitempty"`
	Ports             []string          `json:"ports,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint"`
	Fingerprint       string            `json:"fingerprint,omitempty"`
	IPVersion         string            `json:"ipVersion,omitempty"`
	NetworkTier       string            `json:"networkTier,omitempty"`
	AllowGlobalAccess *bool             `json:"allowGlobalAccess,omitempty"`
	// IsMirroringCollector marks an internal rule as a packet mirroring
	// collector.
	IsMirroringCollector *bool `json:"isMirroringCollector,omitempty"`
}

type forwardingRuleListResponse struct {
	Kind          string                   `json:"kind"`
	ID            string                   `json:"id"`
	Items         []forwardingRuleResponse `json:"items"`
	NextPageToken string                   `json:"nextPageToken,omitempty"`
	SelfLink      string                   `json:"selfLink"`
}
