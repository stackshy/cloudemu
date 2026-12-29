package driver

import (
	"context"
	"strconv"
	"strings"
)

// Tags that hold the fields of a GCP backend service that a target group has no
// place for.
const (
	GCPServiceNameTag           = "cloudemu:gcpBsName"
	GCPServiceScopeTag          = "cloudemu:gcpBsScope"
	GCPServiceSchemeTag         = "cloudemu:gcpBsScheme"
	GCPServiceHealthChecksTag   = "cloudemu:gcpBsHealthChecks" // comma separated
	GCPServiceBackendsTag       = "cloudemu:gcpBsBackends"     // JSON list
	GCPServiceSecurityPolicyTag = "cloudemu:gcpBsSecurityPolicy"
	GCPServiceEdgePolicyTag     = "cloudemu:gcpBsEdgeSecurityPolicy"
	GCPServiceSignedKeysTag     = "cloudemu:gcpBsSignedUrlKeyNames" // JSON list
	GCPServiceGenerationTag     = "cloudemu:gcpBsGeneration"

	// GCPRuleTargetTag holds the target of a forwarding rule.
	GCPRuleTargetTag = "cloudemu:gcpFrTarget"

	// GCPSignedKeyNamesField lists the signed URL keys in a cdnPolicy.
	GCPSignedKeyNamesField = "signedUrlKeyNames"

	// GCPAttachmentSegment is in every reference to a service attachment.
	GCPAttachmentSegment = "/serviceAttachments/"
)

const (
	gcpGlobal = "global"
	gcpZones  = "zones"
	gcpNEGs   = "networkEndpointGroups"
	gcpGroups = "instanceGroups"
)

// GCPBackendRef is the part of a backend of a backend service that is checked.
type GCPBackendRef struct {
	Group         string `json:"group"`
	BalancingMode string `json:"balancingMode"`
}

// GCPBackendServiceRefs are the resources a backend service request names.
type GCPBackendServiceRefs struct {
	Scheme       string
	HealthChecks []string
	Backends     []GCPBackendRef
}

// GCPForwardingRuleRefs are the fields of a new forwarding rule that are checked
// against each other and against other resources. Ports is the length of ports[].
type GCPForwardingRuleRefs struct {
	Scheme    string
	Network   string
	Target    string
	PortRange string
	AllPorts  bool
	Ports     int
}

// GCPLoadBalancingChecks is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider: the rules of Compute Engine on names
// and references between load balancing resources. scope is a region, a zone or
// "global".
type GCPLoadBalancingChecks interface {
	FindGCPBackendService(ctx context.Context, scope, name string) (*TargetGroupInfo, error)
	FindGCPForwardingRule(ctx context.Context, scope, name string) (*LBInfo, error)

	// CheckNewGCPBackendService refuses a name that is taken and a health check,
	// instance group or endpoint group that does not exist.
	CheckNewGCPBackendService(ctx context.Context, scope, name string, refs *GCPBackendServiceRefs) error
	// CheckGCPBackendServicePatch checks what a patch names. The health checks
	// are judged by the stored scheme when refs has none.
	CheckGCPBackendServicePatch(ctx context.Context, scope, name string, refs *GCPBackendServiceRefs) error
	// CheckGCPSecurityPolicy requires the policy ref to exist and to be of
	// policyType. An empty ref detaches the policy.
	CheckGCPSecurityPolicy(ctx context.Context, scope, ref, policyType string) error

	CheckNewGCPForwardingRule(ctx context.Context, scope, name string, rule *GCPForwardingRuleRefs) error
	// CheckGCPRuleTarget checks the new target of an existing rule, which has to
	// be of the type of the old one.
	CheckGCPRuleTarget(ctx context.Context, scope, name, target string) error
	// CheckGCPRuleAttachment requires the service attachment a rule targets to be
	// in the region of the rule and to exist. Any other target passes.
	CheckGCPRuleAttachment(ctx context.Context, scope, target string) error
	// CheckRuleBackendGCP returns the backend service a rule in scope names.
	CheckRuleBackendGCP(ctx context.Context, scope, ref string) (*TargetGroupInfo, error)

	// CheckNewGCPResource checks the name and the references of a new resource
	// of collection.
	CheckNewGCPResource(ctx context.Context, collection, scope string, body map[string]any) error
	// CheckGCPReferences checks the references of a changed one. body can hold
	// just the changed fields.
	CheckGCPReferences(ctx context.Context, collection, scope string, body map[string]any) error
	// CheckGCPUnused refuses the delete of a resource that another one uses.
	CheckGCPUnused(ctx context.Context, collection, scope, name string) error

	// CheckGCPPoolBackup checks the backup of a target pool. ratio is nil when
	// the request has none. An empty target removes the backup.
	CheckGCPPoolBackup(ctx context.Context, scope, target string, ratio *float64) error
	CheckGCPStorageBucket(ctx context.Context, name string) error
	// CheckGCPCachePath checks what a cache invalidation names.
	CheckGCPCachePath(ctx context.Context, path string, cacheTags []string) error
}

// GCPSignedURLKeys is an OPTIONAL, type-asserted capability implemented only by
// the GCP load-balancer provider: the signed URL keys of a backend service or a
// backend bucket, at most three on each.
type GCPSignedURLKeys interface {
	AddGCPSignedURLKey(ctx context.Context, collection, scope, name string, key GCPSignedURLKey) error
	DeleteGCPSignedURLKey(ctx context.Context, collection, scope, name, keyName string) error
}

// GCPSignedURLKey is a 128-bit key in base64url. Only its name is kept.
type GCPSignedURLKey struct {
	KeyName  string `json:"keyName"`
	KeyValue string `json:"keyValue"`
}

// GCPScopedName is the driver name of a rule or a backend service. A regional
// one starts with its region, so that a global one can have the same name.
func GCPScopedName(scope, name string) string {
	if scope == gcpGlobal {
		return name
	}

	return scope + "\x00" + name
}

// GCPGeneration counts the changes of a resource, which its fingerprint is made
// of. BumpGCPGeneration adds one.
func GCPGeneration(tags map[string]string, key string) int {
	n, err := strconv.Atoi(tags[key])
	if err != nil {
		return 0
	}

	return n
}

// BumpGCPGeneration changes the fingerprint of a resource.
func BumpGCPGeneration(tags map[string]string, key string) {
	tags[key] = strconv.Itoa(GCPGeneration(tags, key) + 1)
}

// GCPBackendServiceName is the name in a reference to a backend service.
func GCPBackendServiceName(ref string) string {
	const marker = "/backendServices/"

	if i := strings.LastIndex(ref, marker); i >= 0 {
		return ref[i+len(marker):]
	}

	return ref
}

// ParseGCPGroupRef splits a reference to an instance group or a network endpoint
// group. A regional instance group is in regionInstanceGroups. Any other
// reference returns "".
func ParseGCPGroupRef(ref string) (collection, scope, name string) {
	parts := strings.Split(ref, "/")

	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == gcpGlobal && parts[i+1] == gcpNEGs {
			return gcpNEGs, gcpGlobal, parts[i+2]
		}

		if i+3 >= len(parts) || (parts[i] != gcpZones && parts[i] != "regions") {
			continue
		}

		switch {
		case parts[i+2] == gcpNEGs:
			return gcpNEGs, parts[i+1], parts[i+3]
		case parts[i+2] != gcpGroups:
		case parts[i] == gcpZones:
			return gcpGroups, parts[i+1], parts[i+3]
		default:
			return "regionInstanceGroups", parts[i+1], parts[i+3]
		}
	}

	return "", "", ""
}

// ParseGCPAttachmentRef splits a ".../regions/{r}/serviceAttachments/{n}"
// reference.
func ParseGCPAttachmentRef(ref string) (region, name string, ok bool) {
	const regions = "regions/"

	path, name, found := strings.Cut(ref, GCPAttachmentSegment)
	i := strings.LastIndex(path, regions)

	if !found || i < 0 || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}

	return path[i+len(regions):], name, true
}
