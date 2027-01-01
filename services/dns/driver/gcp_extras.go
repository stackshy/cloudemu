package driver

import "context"

// AlternativeNameServerConfig is the GCP Cloud DNS policy setting that routes a
// network's outbound queries to alternative name servers.
type AlternativeNameServerConfig struct {
	TargetNameServers []ForwardingTarget
	OutboundEndpoints []string
}

// GCPPolicy is a GCP Cloud DNS policy (google_dns_policy): network-level
// inbound forwarding, query logging and alternative name servers.
type GCPPolicy struct {
	ID                      string
	Name                    string
	Description             string
	EnableInboundForwarding bool
	EnableLogging           bool
	Networks                []string
	AlternativeNameServers  *AlternativeNameServerConfig
}

// GCPResponsePolicy is a GCP Cloud DNS response policy
// (google_dns_response_policy).
type GCPResponsePolicy struct {
	ID          string
	Name        string
	Description string
	Networks    []string
	GKEClusters []string
	Labels      map[string]string
}

// RuleRecordSet is one record set of a response policy rule's local data.
type RuleRecordSet struct {
	Name    string
	Type    string
	TTL     int
	Rrdatas []string
}

// GCPResponsePolicyRule is a rule of a GCP Cloud DNS response policy. A rule
// carries either LocalData or a Behavior, never both.
type GCPResponsePolicyRule struct {
	RuleName  string
	DNSName   string
	Behavior  string
	LocalData []RuleRecordSet
}

// ZoneOperation is a recorded GCP Cloud DNS managed-zone operation. OldZone and
// NewZone are the zone before and after the mutation (nil on the missing side).
type ZoneOperation struct {
	ID        string
	Type      string // "insert" | "update"
	User      string
	StartTime string
	OldZone   *ZoneInfo
	NewZone   *ZoneInfo
}

// GCPDNSNameTag is the zone tag the GCP wire layer keeps a zone's dnsName
// under, next to ZoneInfo.DNSName.
const GCPDNSNameTag = "cloudemu:gcpDnsName"

// GCPChange is one applied Cloud DNS change (changes.create): record sets added
// and deleted together.
type GCPChange struct {
	ID        string
	StartTime string
	Additions []RecordInfo
	Deletions []RecordInfo
}

// DNSKeyDigest is a DS digest of a key-signing key.
type DNSKeyDigest struct {
	Type   string // "sha1" | "sha256" | "sha384"
	Digest string
}

// DNSKey is a DNSSEC key of a GCP Cloud DNS managed zone.
type DNSKey struct {
	ID        string
	Type      string // "keySigning" | "zoneSigning"
	Algorithm string
	KeyLength int
	KeyTag    int
	IsActive  bool
	PublicKey string
	Digests   []DNSKeyDigest
}

// GCPZones is the optional capability behind the names and ids of Cloud DNS
// managed zones.
type GCPZones interface {
	// CheckNewZone checks the fields of a new managed zone.
	CheckNewZone(ctx context.Context, name, dnsName, visibility string) error
	// FindZoneID returns the id of the zone with that name or numeric id.
	FindZoneID(ctx context.Context, project, nameOrID string) (string, error)
}

// GCPExtras is the optional GCP Cloud DNS surface beyond the cross-cloud DNS
// driver: policies, response policies and their rules, managed-zone operations
// and DNSSEC keys. The GCP provider implements it next to DNS.
type GCPExtras interface {
	CreatePolicy(ctx context.Context, project string, p *GCPPolicy) (*GCPPolicy, error)
	GetPolicy(ctx context.Context, project, name string) (*GCPPolicy, error)
	ListPolicies(ctx context.Context, project string) ([]GCPPolicy, error)
	// UpdatePolicy replaces the stored policy of the same name with p.
	UpdatePolicy(ctx context.Context, project string, p *GCPPolicy) (*GCPPolicy, error)
	// DeletePolicy fails while the policy is still attached to a network.
	DeletePolicy(ctx context.Context, project, name string) error

	CreateResponsePolicy(ctx context.Context, project string, p *GCPResponsePolicy) (*GCPResponsePolicy, error)
	GetResponsePolicy(ctx context.Context, project, name string) (*GCPResponsePolicy, error)
	ListResponsePolicies(ctx context.Context, project string) ([]GCPResponsePolicy, error)
	UpdateResponsePolicy(ctx context.Context, project string, p *GCPResponsePolicy) (*GCPResponsePolicy, error)
	// DeleteResponsePolicy fails while the policy has rules or networks.
	DeleteResponsePolicy(ctx context.Context, project, name string) error

	CreateResponsePolicyRule(ctx context.Context, project, policy string, r *GCPResponsePolicyRule) (*GCPResponsePolicyRule, error)
	GetResponsePolicyRule(ctx context.Context, project, policy, rule string) (*GCPResponsePolicyRule, error)
	ListResponsePolicyRules(ctx context.Context, project, policy string) ([]GCPResponsePolicyRule, error)
	UpdateResponsePolicyRule(ctx context.Context, project, policy string, r *GCPResponsePolicyRule) (*GCPResponsePolicyRule, error)
	DeleteResponsePolicyRule(ctx context.Context, project, policy, rule string) error

	// RecordZoneOperation appends an operation to the zone's log and assigns its id.
	RecordZoneOperation(ctx context.Context, zoneID string, op *ZoneOperation) (*ZoneOperation, error)
	ListZoneOperations(ctx context.Context, zoneID string) ([]ZoneOperation, error)
	GetZoneOperation(ctx context.Context, zoneID, id string) (*ZoneOperation, error)

	// ValidateRecordSet applies Cloud DNS's record set rules (type, rrdata
	// syntax, routing policy) without storing anything.
	ValidateRecordSet(config *RecordConfig) error
	// ApplyChange deletes and then adds record sets as one unit: every
	// addition is validated before anything is mutated, so a failed change
	// leaves the zone as it was.
	ApplyChange(ctx context.Context, zoneID string, deletions []RecordInfo, additions []RecordConfig) error

	// AppendChange appends a change to the zone's log and assigns its id, the
	// index in that log starting at "0".
	AppendChange(ctx context.Context, zoneID string, change *GCPChange) (*GCPChange, error)
	// ListChanges returns the zone's changes, oldest first.
	ListChanges(ctx context.Context, zoneID string) ([]GCPChange, error)

	// GetZoneChange returns one of the changes of ListChanges.
	GetZoneChange(ctx context.Context, zoneID, id string) (*GCPChange, error)
	// GetDNSKey returns one of the keys of ListDNSKeys.
	GetDNSKey(ctx context.Context, zoneID, id string, digestTypes []string) (*DNSKey, error)

	// ListDNSKeys returns the zone's DNSSEC keys: empty unless DNSSEC is on or
	// transfer. digestTypes selects which DS digests the KSK carries; empty means
	// the recommended sha256.
	ListDNSKeys(ctx context.Context, zoneID string, digestTypes []string) ([]DNSKey, error)
}
