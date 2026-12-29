// Package driver defines the interface for load balancer service implementations.
package driver

import (
	"context"
	"time"
)

// LBConfig describes a load balancer to create.
type LBConfig struct {
	Name           string
	Type           string // "application", "network"
	Scheme         string // "internet-facing", "internal"
	Subnets        []string
	SecurityGroups []string
	IPAddressType  string // "ipv4", "dualstack"
	Tags           map[string]string
	// ResourceGroup is the Azure resource group the load balancer belongs to.
	// Empty keeps the historical "cloud-mock" placeholder group, which is what
	// callers that are not scoped to a resource group (the portable API, AWS
	// and GCP) continue to get.
	ResourceGroup string
}

// LBInfo describes a load balancer.
type LBInfo struct {
	ID      string
	ARN     string
	Name    string
	Type    string
	Scheme  string
	State   string
	DNSName string
	Subnets []string
	// SecurityGroups are the security-group IDs attached to an application
	// load balancer. Network load balancers have none.
	SecurityGroups []string
	// IPAddressType is "ipv4", "dualstack" or (application only)
	// "dualstack-without-public-ipv4"; defaults to "ipv4".
	IPAddressType string
	// CanonicalHostedZoneID is the Route 53 hosted-zone id an alias record must
	// target to point at this load balancer. Route 53 alias records break
	// without it.
	CanonicalHostedZoneID string
	// VPCID is the VPC the load balancer's subnets belong to.
	VPCID string
	// SubnetAZs maps each entry in Subnets to the availability zone it sits in,
	// resolved from the networking driver at create/SetSubnets time. A subnet
	// with no resolvable zone (resolver not wired, or subnet unknown) is absent
	// from the map.
	SubnetAZs map[string]string
	// CreatedTime is when the load balancer was created.
	CreatedTime time.Time
	Tags        map[string]string
}

// HealthCheck describes the health-check configuration of a target group. AWS
// applies protocol-derived defaults for any field left unset on create.
type HealthCheck struct {
	Protocol           string // "HTTP", "HTTPS", "TCP", ...
	Port               string // "traffic-port" or an explicit port number
	Path               string // for HTTP/HTTPS health checks
	IntervalSeconds    int
	TimeoutSeconds     int
	HealthyThreshold   int
	UnhealthyThreshold int
	Matcher            string // e.g. "200" or "200-299" for HTTP matchers
}

// TargetGroupConfig describes a target group to create.
type TargetGroupConfig struct {
	Name        string
	Protocol    string
	Port        int
	VPCID       string
	TargetType  string // "instance", "ip", "lambda", "alb"
	HealthPath  string
	HealthCheck HealthCheck
	Tags        map[string]string
}

// TargetGroupInfo describes a target group.
type TargetGroupInfo struct {
	ID          string
	ARN         string
	Name        string
	Protocol    string
	Port        int
	VPCID       string
	TargetType  string
	HealthPath  string
	HealthCheck HealthCheck
	Tags        map[string]string
	// CreatedTime is when the target group (GCP backend service) was created.
	// Providers that don't track it leave it zero.
	CreatedTime time.Time
}

// ModifyTargetGroupInput carries the mutable health-check fields of a target
// group. A zero/empty field means "leave unchanged".
type ModifyTargetGroupInput struct {
	TargetGroupARN     string
	HealthCheckProto   string
	HealthCheckPort    string
	HealthCheckPath    string
	IntervalSeconds    int
	TimeoutSeconds     int
	HealthyThreshold   int
	UnhealthyThreshold int
	Matcher            string
}

// ModifyRuleInput carries the mutable fields of a listener rule.
type ModifyRuleInput struct {
	RuleARN    string
	Conditions []RuleCondition
	Actions    []RuleAction
}

// RulePriorityPair reprioritizes a single rule.
type RulePriorityPair struct {
	RuleARN  string
	Priority int
}

// ListenerConfig describes a listener to create.
//
// DefaultActions carries the full ELBv2 default-action list (forward, redirect,
// fixed-response), which AWS round-trips verbatim. TargetGroupARN is the simple
// single-forward shortcut the Azure/GCP providers use; AWS ignores it in favor
// of DefaultActions.
type ListenerConfig struct {
	LBARN          string
	Protocol       string
	Port           int
	TargetGroupARN string
	DefaultActions []RuleAction
	// SslPolicy and Certificates apply to TLS-terminating (HTTPS/TLS) listeners.
	SslPolicy    string
	Certificates []Certificate
	Tags         map[string]string
	// MutualAuth is the optional mutual TLS (client certificate) configuration
	// of an HTTPS listener.
	MutualAuth *MutualAuth
}

// ListenerInfo describes a listener. See ListenerConfig for the relationship
// between TargetGroupARN and DefaultActions.
type ListenerInfo struct {
	ARN            string
	LBARN          string
	Protocol       string
	Port           int
	TargetGroupARN string
	DefaultActions []RuleAction
	SslPolicy      string
	Certificates   []Certificate
	Tags           map[string]string
	// MutualAuth is the listener's mutual TLS configuration; nil when never set.
	MutualAuth *MutualAuth
}

// Certificate is a server certificate bound to an HTTPS/TLS listener. The
// listener's default certificate has IsDefault set.
type Certificate struct {
	CertificateArn string
	IsDefault      bool
}

// RuleCondition describes a condition for a listener rule. Field names the
// condition type; Values carries the deprecated flat value list AWS still
// echoes for path-pattern/host-header, while the typed *Config pointers carry
// the full shape of each condition (host-header, path-pattern, http-header,
// query-string, source-ip, http-request-method) so they round-trip on Describe.
type RuleCondition struct {
	Field                   string
	Values                  []string
	HostHeaderConfig        *HostHeaderConditionConfig
	PathPatternConfig       *PathPatternConditionConfig
	HTTPHeaderConfig        *HTTPHeaderConditionConfig
	QueryStringConfig       *QueryStringConditionConfig
	SourceIPConfig          *SourceIPConditionConfig
	HTTPRequestMethodConfig *HTTPRequestMethodConditionConfig
}

// HostHeaderConditionConfig matches the request Host header against patterns.
type HostHeaderConditionConfig struct {
	Values []string
}

// PathPatternConditionConfig matches the request path against patterns.
type PathPatternConditionConfig struct {
	Values []string
}

// HTTPHeaderConditionConfig matches a named HTTP header against patterns.
type HTTPHeaderConditionConfig struct {
	HTTPHeaderName string
	Values         []string
}

// QueryStringConditionConfig matches query-string key/value pairs.
type QueryStringConditionConfig struct {
	Values []QueryStringKeyValue
}

// QueryStringKeyValue is one query-string key/value pattern.
type QueryStringKeyValue struct {
	Key   string
	Value string
}

// SourceIPConditionConfig matches the source IP against CIDRs.
type SourceIPConditionConfig struct {
	Values []string
}

// HTTPRequestMethodConditionConfig matches the HTTP request method.
type HTTPRequestMethodConditionConfig struct {
	Values []string
}

// RuleAction describes an action for a listener default action or a listener
// rule. AWS supports several action types; the emulator round-trips the two
// terminating non-forward actions (redirect, fixed-response) in full alongside
// forward, so the common HTTP->HTTPS redirect and custom fixed-response
// patterns survive a create/describe cycle instead of being silently dropped.
type RuleAction struct {
	Type           string // "forward", "redirect", "fixed-response", "authenticate-cognito", "authenticate-oidc"
	TargetGroupARN string
	// ForwardConfig holds the full weighted target-group set for a "forward"
	// action (canary / blue-green). A single-target forward keeps only
	// TargetGroupARN set; a multi-target forward fills ForwardConfig and sets
	// TargetGroupARN to the primary (first) group, as real ELBv2 reports.
	ForwardConfig       []ForwardTargetGroup
	Order               int
	RedirectConfig      *RedirectActionConfig
	FixedResponseConfig *FixedResponseActionConfig
}

// ForwardTargetGroup is one weighted target group inside a forward action's
// ForwardConfig.
type ForwardTargetGroup struct {
	TargetGroupARN string
	Weight         int32
}

// RedirectActionConfig is the configuration of a "redirect" action. AWS requires
// StatusCode (HTTP_301 or HTTP_302); the remaining fields default to the
// "#{...}" pass-through tokens when unset.
type RedirectActionConfig struct {
	Protocol   string
	Port       string
	Host       string
	Path       string
	Query      string
	StatusCode string
}

// FixedResponseActionConfig is the configuration of a "fixed-response" action.
type FixedResponseActionConfig struct {
	StatusCode  string
	ContentType string
	MessageBody string
}

// RuleConfig describes a listener rule to create.
type RuleConfig struct {
	ListenerARN string
	Priority    int
	Conditions  []RuleCondition
	Actions     []RuleAction
	Tags        map[string]string
}

// RuleInfo describes a listener rule.
type RuleInfo struct {
	ARN         string
	ListenerARN string
	Priority    int
	Conditions  []RuleCondition
	Actions     []RuleAction
	IsDefault   bool
	Tags        map[string]string
}

// ModifyListenerInput describes modifications to apply to a listener. A
// zero/empty field means "leave unchanged".
type ModifyListenerInput struct {
	ListenerARN    string
	Port           int
	Protocol       string
	DefaultActions []RuleAction
	SslPolicy      string
	Certificates   []Certificate
	// MutualAuth replaces the listener's mutual TLS configuration when non-nil.
	MutualAuth *MutualAuth
}

// LBAttributes describes configurable attributes of a load balancer.
type LBAttributes struct {
	IdleTimeout        int
	DeletionProtection bool
	AccessLogsEnabled  bool
	AccessLogsBucket   string
	// Extra holds attributes outside the typed set above, keyed by their AWS
	// attribute name (load_balancing.cross_zone.enabled and friends). AWS
	// models attributes as open key/value pairs and adds new ones over time,
	// so a fixed struct silently drops whatever it has not been taught, and a
	// caller reading back its own write would get a wrong answer.
	Extra map[string]string
}

// Target identifies a target (e.g., instance) in a target group.
type Target struct {
	ID   string
	Port int
	// AvailabilityZone is the optional AZ of an ip target; "all" lets an
	// address outside the target group's VPC and the private ranges register.
	AvailabilityZone string
}

// TargetHealth describes the health status of a target.
type TargetHealth struct {
	Target      Target
	State       string // "healthy", "unhealthy", "draining", "initial"
	Reason      string // AWS reason code, e.g. "Elb.RegistrationInProgress"
	Description string
}

// LoadBalancer is the interface that load balancer provider implementations must satisfy.
//
//cloudemu:primary
type LoadBalancer interface {
	CreateLoadBalancer(ctx context.Context, config LBConfig) (*LBInfo, error)
	DeleteLoadBalancer(ctx context.Context, arn string) error
	DescribeLoadBalancers(ctx context.Context, arns []string) ([]LBInfo, error)

	CreateTargetGroup(ctx context.Context, config TargetGroupConfig) (*TargetGroupInfo, error)
	DeleteTargetGroup(ctx context.Context, arn string) error
	DescribeTargetGroups(ctx context.Context, arns []string) ([]TargetGroupInfo, error)

	CreateListener(ctx context.Context, config ListenerConfig) (*ListenerInfo, error)
	DeleteListener(ctx context.Context, arn string) error
	DescribeListeners(ctx context.Context, lbARN string) ([]ListenerInfo, error)

	CreateRule(ctx context.Context, config RuleConfig) (*RuleInfo, error)
	DeleteRule(ctx context.Context, ruleARN string) error
	DescribeRules(ctx context.Context, listenerARN string) ([]RuleInfo, error)

	ModifyListener(ctx context.Context, input ModifyListenerInput) error

	GetLBAttributes(ctx context.Context, lbARN string) (*LBAttributes, error)
	PutLBAttributes(ctx context.Context, lbARN string, attrs LBAttributes) error

	RegisterTargets(ctx context.Context, targetGroupARN string, targets []Target) error
	DeregisterTargets(ctx context.Context, targetGroupARN string, targets []Target) error
	DescribeTargetHealth(ctx context.Context, targetGroupARN string) ([]TargetHealth, error)
	SetTargetHealth(ctx context.Context, targetGroupARN string, targetID string, state string) error
}

// LBAttributeUpdater is implemented by drivers that can apply a partial
// attribute update atomically.
//
// Attribute modification is a read-modify-write, and doing it as a Get
// followed by a Put drops the lock in between: two overlapping updates on one
// load balancer each read the same base and the second write silently
// discards the first. A driver that can hold the lock across both halves
// implements this; callers fall back to Get/Put when it does not.
type LBAttributeUpdater interface {
	UpdateLBAttributes(
		ctx context.Context, lbARN string, apply func(*LBAttributes),
	) (*LBAttributes, error)
}

// TargetGroupModifier is implemented by drivers that can apply a partial
// health-check update to an existing target group (ELBv2 ModifyTargetGroup).
type TargetGroupModifier interface {
	ModifyTargetGroup(ctx context.Context, input ModifyTargetGroupInput) (*TargetGroupInfo, error)
}

// RuleModifier is implemented by drivers that can modify a listener rule's
// conditions/actions and reprioritize rules (ELBv2 ModifyRule /
// SetRulePriorities).
type RuleModifier interface {
	ModifyRule(ctx context.Context, input ModifyRuleInput) (*RuleInfo, error)
	SetRulePriorities(ctx context.Context, pairs []RulePriorityPair) ([]RuleInfo, error)
}

// ListenerGetter is implemented by drivers that can fetch a single listener by
// ARN, letting a handler echo the full listener after a ModifyListener call
// (the base ModifyListener returns only an error).
type ListenerGetter interface {
	GetListener(ctx context.Context, listenerARN string) (*ListenerInfo, error)
}

// RuleGetter is implemented by drivers that can fetch a single listener rule
// by ARN, letting a handler resolve a rule's tags (ELBv2 DescribeTags accepts
// listener-rule ARNs, and DescribeRules only looks up by parent listener ARN,
// not by the rule's own ARN).
type RuleGetter interface {
	GetRule(ctx context.Context, ruleARN string) (*RuleInfo, error)
}

// LBNetworkModifier is implemented by drivers that can replace the security
// groups or subnets of an existing load balancer (ELBv2 SetSecurityGroups /
// SetSubnets). SetSubnets returns the resulting subnet list.
type LBNetworkModifier interface {
	SetSecurityGroups(ctx context.Context, lbARN string, securityGroups []string) error
	SetSubnets(ctx context.Context, lbARN string, subnets []string) ([]string, error)
}

// IPAddressTypeSetter is implemented by drivers that can change the IP address
// type of an existing load balancer (ELBv2 SetIpAddressType). It returns the
// resulting type.
type IPAddressTypeSetter interface {
	SetIPAddressType(ctx context.Context, lbARN, ipAddressType string) (string, error)
}

// TargetGroupAttributeStore is implemented by drivers that store per-target-group
// key/value attributes (ELBv2 DescribeTargetGroupAttributes /
// ModifyTargetGroupAttributes). Both methods return the full attribute set,
// protocol-derived defaults included, so a caller reads back exactly what real
// ELBv2 reports. ModifyTargetGroupAttributes merges updates over the stored set.
type TargetGroupAttributeStore interface {
	GetTargetGroupAttributes(ctx context.Context, targetGroupARN string) (map[string]string, error)
	ModifyTargetGroupAttributes(
		ctx context.Context, targetGroupARN string, updates map[string]string,
	) (map[string]string, error)
}

// ListenerAttributeStore is implemented by drivers that store per-listener
// key/value attributes (ELBv2 DescribeListenerAttributes /
// ModifyListenerAttributes). Both methods return the full attribute set,
// load-balancer-type-derived defaults included, so a caller reads back exactly
// what real ELBv2 reports. ModifyListenerAttributes merges updates over the
// stored set.
type ListenerAttributeStore interface {
	GetListenerAttributes(ctx context.Context, listenerARN string) (map[string]string, error)
	ModifyListenerAttributes(
		ctx context.Context, listenerARN string, updates map[string]string,
	) (map[string]string, error)
}

// ListenerCertificateStore is implemented by drivers that keep a listener's
// additional (SNI) certificate list apart from its default certificate (ELBv2
// AddListenerCertificates / RemoveListenerCertificates /
// DescribeListenerCertificates). ListenerInfo.Certificates holds only the
// default certificate; ModifyListener never touches this list.
//
// AddListenerCertificates is idempotent for an ARN already in the list and
// reports a ResourceExhausted error past the per-listener quota. Removing the
// default certificate is a FailedPrecondition. ListListenerCertificates returns
// the default certificate first (IsDefault set) followed by the list entries,
// so a certificate that is both appears twice, as on real ELBv2.
type ListenerCertificateStore interface {
	AddListenerCertificates(ctx context.Context, listenerARN string, certificateARNs []string) ([]Certificate, error)
	RemoveListenerCertificates(ctx context.Context, listenerARN string, certificateARNs []string) error
	ListListenerCertificates(ctx context.Context, listenerARN string) ([]Certificate, error)
}

// Reasons of the ELBv2 errors: the documented ELBv2 error codes.
// https://docs.aws.amazon.com/elasticloadbalancing/latest/APIReference/CommonErrors.html
const (
	ELBReasonInvalidTarget     = "InvalidTarget"
	ELBReasonTooManyTargets    = "TooManyTargets"
	ELBReasonSSLPolicyNotFound = "SSLPolicyNotFound"
)

// SSLCipher is one cipher of an SSL policy; Priority starts at 1.
type SSLCipher struct {
	Name     string
	Priority int
}

// SSLPolicy is a predefined ELBv2 TLS security policy.
type SSLPolicy struct {
	Name                   string
	Protocols              []string
	Ciphers                []SSLCipher
	SupportedLoadBalancers []string
}

// SSLPolicyDescriber is implemented by drivers that serve the predefined ELBv2
// security-policy catalog (DescribeSSLPolicies). An empty names slice returns
// every policy; an empty lbType matches every load balancer type. An unknown
// name is a NotFound with ELBReasonSSLPolicyNotFound.
type SSLPolicyDescriber interface {
	DescribeSSLPolicies(ctx context.Context, names []string, lbType string) ([]SSLPolicy, error)
}

// AccountLimit is one ELBv2 account quota; Max is a string, as on the wire.
type AccountLimit struct {
	Name string
	Max  string
}

// AccountLimitsDescriber is implemented by drivers that report the account
// quotas (DescribeAccountLimits).
type AccountLimitsDescriber interface {
	DescribeAccountLimits(ctx context.Context) ([]AccountLimit, error)
}

// Mutual TLS modes of a listener (MutualAuthenticationAttributes.Mode).
const (
	MutualAuthOff         = "off"
	MutualAuthPassthrough = "passthrough"
	MutualAuthVerify      = "verify"
)

// MutualAuth is a listener's mutual TLS configuration. AdvertiseCANames is
// "on" or "off"; AssociationStatus is "active" or "removed" and is set by the
// provider.
type MutualAuth struct {
	Mode                          string
	TrustStoreARN                 string
	IgnoreClientCertificateExpiry bool
	AdvertiseCANames              string
	AssociationStatus             string
}

// Trust store statuses.
const (
	TrustStoreCreating = "CREATING"
	TrustStoreActive   = "ACTIVE"
)

// TrustStore describes a mutual TLS trust store.
type TrustStore struct {
	Name                   string
	ARN                    string
	Status                 string
	NumberOfCACertificates int
	TotalRevokedEntries    int64
	Tags                   map[string]string
}

// BundleSource names an S3 object ELBv2 reads a CA bundle or revocation list
// from. Version is optional.
type BundleSource struct {
	Bucket  string
	Key     string
	Version string
	// RevocationType is the kind of a revocation list: CRL, also when empty.
	RevocationType string
}

// TrustStoreRevocation describes one revocation list of a trust store.
type TrustStoreRevocation struct {
	ID                     int64
	Type                   string
	TrustStoreARN          string
	NumberOfRevokedEntries int64
}

// StoredObject locates the S3 object a trust store keeps as its bundle or
// revocation list: the version observed when it was read pins the content.
type StoredObject struct {
	Bucket  string
	Key     string
	Version string
}

// TrustStoreManager is implemented by drivers that support ELBv2 trust stores
// for mutual TLS (CreateTrustStore .. GetResourcePolicy). CA bundles and
// revocation lists are read from S3 when created or added.
type TrustStoreManager interface {
	CreateTrustStore(ctx context.Context, name string, src BundleSource, tags map[string]string) (*TrustStore, error)
	DescribeTrustStores(ctx context.Context, arns, names []string) ([]TrustStore, error)
	ModifyTrustStore(ctx context.Context, arn string, src BundleSource) (*TrustStore, error)
	DeleteTrustStore(ctx context.Context, arn string) error
	GetTrustStoreBundle(ctx context.Context, arn string) (*StoredObject, error)

	AddTrustStoreRevocations(ctx context.Context, arn string, srcs []BundleSource) ([]TrustStoreRevocation, error)
	RemoveTrustStoreRevocations(ctx context.Context, arn string, ids []int64) error
	DescribeTrustStoreRevocations(ctx context.Context, arn string, ids []int64) ([]TrustStoreRevocation, error)
	GetTrustStoreRevocationContent(ctx context.Context, arn string, id int64) (*StoredObject, error)

	DescribeTrustStoreAssociations(ctx context.Context, arn string) ([]string, error)
	DeleteSharedTrustStoreAssociation(ctx context.Context, trustStoreARN, resourceARN string) error
	GetResourcePolicy(ctx context.Context, resourceARN string) (string, error)
}

// ZoneCapacity is one availability zone's slice of a capacity reservation.
type ZoneCapacity struct {
	AvailabilityZone string
	EffectiveUnits   float64
	State            string // provisioned | pending | rebalancing | failed
}

// CapacityReservation is a load balancer's reserved minimum capacity.
// MinUnits is 0 when nothing is reserved.
type CapacityReservation struct {
	MinUnits                  int32
	LastModified              time.Time
	DecreaseRequestsRemaining int32
	Zones                     []ZoneCapacity
}

// CapacityReservationManager is implemented by drivers that support ELBv2
// capacity (LCU) reservations. Modify takes the new minimum units, or reset to
// clear the reservation.
type CapacityReservationManager interface {
	DescribeCapacityReservation(ctx context.Context, lbARN string) (*CapacityReservation, error)
	ModifyCapacityReservation(ctx context.Context, lbARN string, minUnits *int32, reset bool) (*CapacityReservation, error)
}

// Reasons of the ELBv2 trust store and capacity reservation errors.
const (
	ELBReasonTrustStoreNotFound            = "TrustStoreNotFound"
	ELBReasonTrustStoreInUse               = "TrustStoreInUse"
	ELBReasonTrustStoreNotReady            = "TrustStoreNotReady"
	ELBReasonDuplicateTrustStoreName       = "DuplicateTrustStoreName"
	ELBReasonTooManyTrustStores            = "TooManyTrustStores"
	ELBReasonCaBundleNotFound              = "CaCertificatesBundleNotFound"
	ELBReasonInvalidCaBundle               = "InvalidCaCertificatesBundle"
	ELBReasonInvalidRevocationContent      = "InvalidRevocationContent"
	ELBReasonRevocationContentNotFound     = "RevocationContentNotFound"
	ELBReasonRevocationIDNotFound          = "RevocationIdNotFound"
	ELBReasonTooManyRevocationEntries      = "TooManyTrustStoreRevocationEntries"
	ELBReasonAssociationNotFound           = "AssociationNotFound"
	ELBReasonDeleteAssociationSameAccount  = "DeleteAssociationSameAccount"
	ELBReasonResourceNotFound              = "ResourceNotFound"
	ELBReasonCapacityUnitsLimitExceeded    = "CapacityUnitsLimitExceeded"
	ELBReasonCapacityReservationPending    = "CapacityReservationPending"
	ELBReasonCapacityDecreaseLimitExceeded = "CapacityDecreaseRequestLimitExceeded"
	ELBReasonInvalidConfigurationRequest   = "InvalidConfigurationRequest"
	ELBReasonLoadBalancerNotFound          = "LoadBalancerNotFound"
	ELBReasonDuplicateListener             = "DuplicateListener"
)

// NameFilter is implemented by drivers that find load balancers and target
// groups by name. The result holds those the ARNs or the names select; names
// that select nothing answer not found.
type NameFilter interface {
	DescribeLoadBalancersByName(ctx context.Context, arns, names []string) ([]LBInfo, error)
	DescribeTargetGroupsByName(ctx context.Context, arns, names []string) ([]TargetGroupInfo, error)
}
