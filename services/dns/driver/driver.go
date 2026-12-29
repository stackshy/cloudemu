// Package driver defines the interface for DNS service implementations.
package driver

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// VPCAssociation identifies an Amazon VPC associated with an AWS Route 53
// private hosted zone. Other providers leave it unused.
type VPCAssociation struct {
	VPCID     string
	VPCRegion string
}

// DNSKeySpec is one key specification within a GCP Cloud DNS DNSSEC config.
// Other providers leave it unused.
type DNSKeySpec struct {
	Algorithm string
	KeyLength int
	KeyType   string // "keySigning" | "zoneSigning"
}

// DNSSECConfig is the GCP Cloud DNS DNSSEC configuration of a managed zone.
// Other providers leave it nil.
type DNSSECConfig struct {
	State           string // "off" | "on" | "transfer"
	NonExistence    string // "nsec" | "nsec3"
	DefaultKeySpecs []DNSKeySpec
}

// VisibilityNetwork is a VPC network a GCP Cloud DNS private zone is visible
// to (privateVisibilityConfig.networks[]). Other providers leave it nil.
type VisibilityNetwork struct {
	NetworkURL string
}

// ForwardingTarget is one forwarding target of a GCP Cloud DNS private zone
// (forwardingConfig.targetNameServers[]). Other providers leave it unused.
type ForwardingTarget struct {
	IPv4Address    string
	ForwardingPath string // "" | "default" | "private"
}

// ForwardingConfig is the GCP Cloud DNS private-zone forwarding configuration.
// Other providers leave it nil.
type ForwardingConfig struct {
	TargetNameServers []ForwardingTarget
}

// PeeringConfig is the GCP Cloud DNS private-zone peering configuration: the
// network whose DNS records the zone resolves against. Other providers leave it
// nil.
type PeeringConfig struct {
	TargetNetworkURL string
}

// CloudLoggingConfig is the GCP Cloud DNS zone query-logging configuration.
// Other providers leave it nil.
type CloudLoggingConfig struct {
	EnableLogging bool
}

// ZoneConfig describes a DNS zone to create.
type ZoneConfig struct {
	Name    string
	Private bool
	// DNSName is the GCP Cloud DNS suffix of the zone ("example.com."), whose
	// Name is only a label. Other providers leave it empty.
	DNSName string
	Tags    map[string]string
	// CallerReference is the AWS Route 53 caller-supplied idempotency token,
	// persisted and returned verbatim on Get/List. Other providers leave it
	// empty.
	CallerReference string
	// Comment is the AWS Route 53 hosted-zone comment, persisted and returned on
	// Create/Get. Other providers leave it empty.
	Comment string
	// VPCs are the Amazon VPCs a Route 53 private hosted zone is associated with
	// at create time. A non-empty list marks the zone private. Other providers
	// leave it nil.
	VPCs []VPCAssociation
	// Scope records the cloud-side container the zone was created in (Azure
	// subscription/resource group or GCP project). The zero value is unscoped.
	Scope scope.Scope
	// DNSSECConfig is the GCP Cloud DNS DNSSEC configuration to apply. Other
	// providers leave it nil.
	DNSSECConfig *DNSSECConfig
	// ReplaceDNSSEC makes UpdateZone replace the stored DNSSECConfig: a field
	// left out gets the Cloud DNS default. Without it the field is kept.
	ReplaceDNSSEC bool
	// VisibilityNetworks are the VPC networks a GCP Cloud DNS private zone is
	// visible to. Other providers leave it nil.
	VisibilityNetworks []VisibilityNetwork
	// ForwardingConfig, PeeringConfig and CloudLoggingConfig are the GCP Cloud
	// DNS private-zone settings. Other providers leave them nil.
	ForwardingConfig   *ForwardingConfig
	PeeringConfig      *PeeringConfig
	CloudLoggingConfig *CloudLoggingConfig
}

// ZoneInfo describes a DNS zone.
type ZoneInfo struct {
	ID          string
	Name        string
	Private     bool
	RecordCount int
	Tags        map[string]string
	// DNSName is the GCP Cloud DNS suffix of the zone. Other providers leave it
	// empty and use Name.
	DNSName string
	// CallerReference is the AWS Route 53 caller-supplied idempotency token as
	// stored on create. Other providers leave it empty.
	CallerReference string
	// Comment is the AWS Route 53 hosted-zone comment as stored on create. Other
	// providers leave it empty.
	Comment string
	// VPCs are the Amazon VPCs a Route 53 private hosted zone is currently
	// associated with. Other providers leave it nil.
	VPCs []VPCAssociation
	// Scope is the container the zone lives in; scoped list endpoints filter
	// on it. The zero value is unscoped and visible everywhere.
	Scope scope.Scope
	// DNSSECConfig is the GCP Cloud DNS DNSSEC configuration as stored on
	// create/patch. Other providers leave it nil.
	DNSSECConfig *DNSSECConfig
	// VisibilityNetworks are the VPC networks a GCP Cloud DNS private zone is
	// visible to. Other providers leave it nil.
	VisibilityNetworks []VisibilityNetwork
	// ForwardingConfig, PeeringConfig and CloudLoggingConfig are the GCP Cloud
	// DNS private-zone settings. Other providers leave them nil.
	ForwardingConfig   *ForwardingConfig
	PeeringConfig      *PeeringConfig
	CloudLoggingConfig *CloudLoggingConfig
	// CreatedAt is the GCP Cloud DNS creationTime, stamped by the provider.
	// Other providers leave it zero.
	CreatedAt time.Time
}

// AliasTarget describes an AWS Route 53 alias target (an A/AAAA record that
// points at another AWS resource instead of an IP). Other providers leave it
// nil.
type AliasTarget struct {
	DNSName              string
	HostedZoneID         string
	EvaluateTargetHealth bool
}

// GeoLocation describes an AWS Route 53 geolocation routing constraint. Other
// providers leave it nil.
type GeoLocation struct {
	ContinentCode   string
	CountryCode     string
	SubdivisionCode string
}

// SOARecord carries the editable timing fields of an Azure DNS zone's apex SOA
// record set. Azure lets a caller edit an SOA record set's refresh/retry/expire
// times, minimum TTL, serial number and email; the host (authoritative name
// server) is read-only. Other providers leave it nil, and the auto-created apex
// SOA leaves it nil too so it reads back Azure's platform defaults.
type SOARecord struct {
	Email        string
	SerialNumber int64
	RefreshTime  int64
	RetryTime    int64
	ExpireTime   int64
	MinimumTTL   int64
}

// RecordConfig describes a DNS record.
type RecordConfig struct {
	ZoneID string
	Name   string
	Type   string // "A", "AAAA", "CNAME", "MX", "TXT", "NS", "SOA", "SRV"
	TTL    int
	Values []string
	Weight *int // for weighted routing, nil means not weighted
	SetID  string
	// Routing/alias attributes below are AWS Route 53 specific; other providers
	// leave them zero. They round-trip on a record set the same way Weight/SetID
	// do so weighted/latency/failover/geo/alias records are faithful.
	Failover         string // "PRIMARY" | "SECONDARY", empty when not a failover record
	Region           string // latency-based routing region, empty otherwise
	HealthCheckID    string
	MultiValueAnswer *bool
	GeoLocation      *GeoLocation
	AliasTarget      *AliasTarget
	// SOA carries the editable Azure SOA timing fields so a caller-edited apex
	// SOA reads back the edited values. Nil for non-SOA records and for the
	// auto-created apex SOA (which reads back platform defaults).
	SOA *SOARecord
	// RoutingPolicy is the GCP Cloud DNS routing policy of a record set that
	// has no static Values. Other providers ignore it.
	RoutingPolicy *RoutingPolicy
}

// RecordInfo describes a DNS record.
type RecordInfo struct {
	ZoneID string
	Name   string
	Type   string
	TTL    int
	Values []string
	Weight *int
	SetID  string
	// AWS Route 53 routing/alias attributes; other providers leave them zero.
	Failover         string
	Region           string
	HealthCheckID    string
	MultiValueAnswer *bool
	GeoLocation      *GeoLocation
	AliasTarget      *AliasTarget
	// SOA carries the editable Azure SOA timing fields as stored. Nil for
	// non-SOA records and for the auto-created apex SOA.
	SOA *SOARecord
	// RoutingPolicy is the GCP Cloud DNS routing policy, nil otherwise.
	RoutingPolicy *RoutingPolicy
	// ETag is the Azure DNS record set's current entity tag, minted fresh on
	// every create/update so an If-Match/If-None-Match precondition on a later
	// write has something to compare against. Other providers leave it empty.
	ETag string
}

// HealthCheckConfig describes a health check to create.
type HealthCheckConfig struct {
	Endpoint         string // IP or domain
	Port             int
	Protocol         string // "HTTP", "HTTPS", "TCP"
	Path             string // for HTTP/HTTPS
	IntervalSeconds  int
	FailureThreshold int
	Tags             map[string]string

	// The fields below are AWS Route 53 only. Other providers ignore them.
	// On update, a nil pointer or slice and an empty string leave the stored
	// value unchanged.

	// SearchString is the text an HTTP_STR_MATCH or HTTPS_STR_MATCH check
	// looks for in the response body.
	SearchString string
	// Inverted reports the check as healthy when it fails, and the reverse.
	Inverted *bool
	// HealthThreshold is how many child checks must be healthy for a
	// CALCULATED check to be healthy.
	HealthThreshold *int
	// ChildHealthChecks are the IDs of the checks a CALCULATED check watches.
	ChildHealthChecks []string
	// AlarmIdentifier names the CloudWatch alarm a CLOUDWATCH_METRIC check watches.
	AlarmIdentifier *HealthCheckAlarm
	// InsufficientDataHealthStatus is the status a CLOUDWATCH_METRIC check
	// reports while its alarm has too little data.
	InsufficientDataHealthStatus string
	// CallerReference is the caller's own name for the create request.
	CallerReference string
	// MeasureLatency asks for latency graphs of an endpoint check.
	MeasureLatency *bool
	// EnableSNI sends the host name in the TLS handshake of an HTTPS check.
	EnableSNI *bool
	// Disabled stops the check's requests and counts it as healthy.
	Disabled *bool
	// Regions are the regions an endpoint check probes from.
	Regions []string
}

// HealthCheckAlarm identifies a CloudWatch alarm by region and name.
type HealthCheckAlarm struct {
	Region string
	Name   string
}

// HealthCheckInfo describes a health check.
type HealthCheckInfo struct {
	ID               string
	Endpoint         string
	Port             int
	Protocol         string
	Path             string
	IntervalSeconds  int
	FailureThreshold int
	Status           string // "HEALTHY", "UNHEALTHY"
	Tags             map[string]string

	// AWS Route 53 only fields. See HealthCheckConfig.
	SearchString                 string
	Inverted                     bool
	HealthThreshold              int
	ChildHealthChecks            []string
	AlarmIdentifier              *HealthCheckAlarm
	InsufficientDataHealthStatus string
	CallerReference              string
	MeasureLatency               bool
	EnableSNI                    bool
	Disabled                     bool
	Regions                      []string
}

// ChangeInfo is a Route 53 change: its id, status and submit time.
type ChangeInfo struct {
	ID          string
	Status      string
	SubmittedAt time.Time
}

// DNS is the interface that DNS provider implementations must satisfy.
//
//cloudemu:primary
type DNS interface {
	CreateZone(ctx context.Context, config ZoneConfig) (*ZoneInfo, error)
	DeleteZone(ctx context.Context, id string) error
	GetZone(ctx context.Context, id string) (*ZoneInfo, error)
	ListZones(ctx context.Context, filter scope.Scope) ([]ZoneInfo, error)
	// UpdateZone applies the mutable fields (tags) of an existing zone,
	// mirroring ARM CreateOrUpdate-on-existing. It matches the zone by name.
	UpdateZone(ctx context.Context, config ZoneConfig) (*ZoneInfo, error)

	CreateRecord(ctx context.Context, config RecordConfig) (*RecordInfo, error)
	DeleteRecord(ctx context.Context, zoneID, name, recordType string) error
	GetRecord(ctx context.Context, zoneID, name, recordType string) (*RecordInfo, error)
	ListRecords(ctx context.Context, zoneID string) ([]RecordInfo, error)
	UpdateRecord(ctx context.Context, config RecordConfig) (*RecordInfo, error)

	// Health Checks
	CreateHealthCheck(ctx context.Context, config HealthCheckConfig) (*HealthCheckInfo, error)
	DeleteHealthCheck(ctx context.Context, id string) error
	GetHealthCheck(ctx context.Context, id string) (*HealthCheckInfo, error)
	ListHealthChecks(ctx context.Context) ([]HealthCheckInfo, error)
	UpdateHealthCheck(ctx context.Context, id string, config HealthCheckConfig) (*HealthCheckInfo, error)
	SetHealthCheckStatus(ctx context.Context, id, status string) error
}
