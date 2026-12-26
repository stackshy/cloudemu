package driver

import (
	"context"
	"strings"
)

// GCPResource is an opaque GCP global/regional Compute Load Balancing resource
// (healthChecks, targetPools, urlMaps) that the portable LoadBalancer model
// can't express. The GCP wire handler stores the decoded insert/patch body
// verbatim and re-emits it, so every field the client sent round-trips exactly.
// Server-injected identity (ID, CreationTimestamp) lives alongside the body.
type GCPResource struct {
	Collection        string         // "healthChecks", "targetPools", "urlMaps"
	Scope             string         // "global" or a region name
	Name              string         // user-assigned resource name (key)
	ID                string         // numeric string, GCP wire ID
	CreationTimestamp string         // RFC3339
	Body              map[string]any // decoded insert body
}

// GCPComputeResourceStore is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It persists opaque GCP Compute Load
// Balancing resources (healthChecks, targetPools, urlMaps) that have no
// cross-provider driver model, keyed by (collection, scope, name). Non-GCP
// providers do not implement it.
type GCPComputeResourceStore interface {
	// PutGCPResource stores res, returning AlreadyExists when a resource with
	// the same (collection, scope, name) already exists. An instance group also
	// shares its name with the managed ones (see GCPManagedInstanceGroups).
	PutGCPResource(ctx context.Context, res GCPResource) error
	// GetGCPResource returns the stored resource, or NotFound.
	GetGCPResource(ctx context.Context, collection, scope, name string) (*GCPResource, error)
	// ListGCPResources returns every resource in a (collection, scope) bucket.
	ListGCPResources(ctx context.Context, collection, scope string) ([]GCPResource, error)
	// DeleteGCPResource removes the resource, returning NotFound when absent. An
	// instance or network endpoint group a backend service uses is a
	// FailedPrecondition, and a managed instance group an InvalidArgument.
	DeleteGCPResource(ctx context.Context, collection, scope, name string) error
	// UpdateGCPResource applies mutate to the stored resource in place under the
	// store lock (compute *.patch / *.update), returning NotFound when absent.
	// The handler decides patch-merge vs full-replace by what mutate does to Body.
	UpdateGCPResource(ctx context.Context, collection, scope, name string, mutate func(*GCPResource)) error
}

// GCPBackendServicePatcher is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It applies an in-place mutation to a
// backend-service-backed target group (GCP compute.backendServices.patch),
// holding the store lock across the read-modify-write so overlapping patches
// don't lose updates. Non-GCP providers do not implement it.
type GCPBackendServicePatcher interface {
	// PatchGCPBackendService looks up the target group by its GCP name and
	// applies mutate to it in place, returning NotFound when no such backend
	// service exists.
	PatchGCPBackendService(ctx context.Context, name string, mutate func(*TargetGroupInfo)) error
}

// GCPForwardingRulePatcher is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It applies mutate to the
// forwarding-rule-backed load balancer under the store lock
// (forwardingRules.setLabels / patch). mutate receives a copy whose Tags map is
// not shared with the stored record; when it returns an error the record is left
// unchanged and that error is returned. Returns NotFound when the rule does not
// exist.
type GCPForwardingRulePatcher interface {
	PatchGCPForwardingRule(ctx context.Context, name string, mutate func(*LBInfo) error) error
}

// GCPBackendBucketCollection is the Collection a Cloud CDN backend bucket is
// stored under; backend buckets are always global.
const GCPBackendBucketCollection = "backendBuckets"

// GCPBackendBucketStore is an OPTIONAL, type-asserted capability implemented
// only by the GCP load-balancer provider. It persists Cloud CDN backend buckets
// (compute.backendBuckets): a global load-balancer backend that serves a Cloud
// Storage bucket. Records are GCPResource values (Collection
// GCPBackendBucketCollection, Scope "global") living alongside the other
// opaque GCP resources, so they snapshot and restore with them. Non-GCP
// providers do not implement it.
type GCPBackendBucketStore interface {
	// InsertGCPBackendBucket stores res, returning AlreadyExists when a backend
	// bucket with the same name already exists.
	InsertGCPBackendBucket(ctx context.Context, res GCPResource) error
	// GetGCPBackendBucket returns the named backend bucket, or NotFound.
	GetGCPBackendBucket(ctx context.Context, name string) (*GCPResource, error)
	// ListGCPBackendBuckets returns every backend bucket.
	ListGCPBackendBuckets(ctx context.Context) ([]GCPResource, error)
	// UpdateGCPBackendBucket applies mutate to the named backend bucket under
	// the store lock (compute backendBuckets.patch / update /
	// setEdgeSecurityPolicy). When mutate returns an error the stored record is
	// left unchanged and that error is returned; mutate must therefore replace
	// Body rather than edit the stored map in place. Returns NotFound when absent.
	UpdateGCPBackendBucket(ctx context.Context, name string, mutate func(*GCPResource) error) error
	// DeleteGCPBackendBucket removes the named backend bucket, returning
	// NotFound when absent.
	DeleteGCPBackendBucket(ctx context.Context, name string) error
}

// Collections a backend service's backends can point at.
const (
	GCPInstanceGroupCollection        = "instanceGroups"
	GCPRegionInstanceGroupCollection  = "regionInstanceGroups"
	GCPNetworkEndpointGroupCollection = "networkEndpointGroups"
)

// Tags of a backend-service-backed target group that the wire handler writes and
// the provider reads: the JSON list of backends, and the name the client gave the
// backend service.
const (
	GCPBackendServiceBackendsTag = "cloudemu:gcpBsBackends"
	GCPBackendServiceNameTag     = "cloudemu:gcpBsName"
)

// ParseGCPBackendGroup splits a backend's group reference into the collection,
// scope and name its GCPResource is stored under. A
// ".../zones/{z}/instanceGroups/{n}" reference maps to the zonal
// GCPInstanceGroupCollection and ".../regions/{r}/instanceGroups/{n}" to
// GCPRegionInstanceGroupCollection. A network endpoint group is zonal, regional or
// global. The scope is the zone or region name, or "global". Returns empty strings
// when ref names neither kind of group.
func ParseGCPBackendGroup(ref string) (collection, scope, name string) {
	const global, zones, regions = "global", "zones", "regions"

	parts := strings.Split(ref, "/")

	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == global && parts[i+1] == GCPNetworkEndpointGroupCollection {
			return GCPNetworkEndpointGroupCollection, global, parts[i+2]
		}

		if i+3 >= len(parts) || (parts[i] != zones && parts[i] != regions) {
			continue
		}

		switch {
		case parts[i+2] == GCPNetworkEndpointGroupCollection:
			return GCPNetworkEndpointGroupCollection, parts[i+1], parts[i+3]
		case parts[i+2] != GCPInstanceGroupCollection:
		case parts[i] == zones:
			return GCPInstanceGroupCollection, parts[i+1], parts[i+3]
		default:
			return GCPRegionInstanceGroupCollection, parts[i+1], parts[i+3]
		}
	}

	return "", "", ""
}

// GCPManagedInstanceGroups is an OPTIONAL capability implemented only by the GCP
// load-balancer provider. It owns the names of the instance groups that managed
// instance groups create, which they share with the unmanaged instance groups
// stored as GCPResource values. One lock covers these names, the unmanaged groups
// and the backends of backend services. The compute provider calls it when a
// managed instance group is created or deleted. scope is a zone or region name.
type GCPManagedInstanceGroups interface {
	// ClaimGCPManagedInstanceGroup takes the name for a new managed group,
	// returning AlreadyExists when any instance group has it.
	ClaimGCPManagedInstanceGroup(project, scope, name string) error
	// RetireGCPManagedInstanceGroup starts the delete of a managed group. It
	// returns FailedPrecondition when a backend service uses the group, and
	// NotFound when there is none or its delete has started. The name stays taken,
	// and no backend service can use it, until SetGCPManagedInstanceGroup.
	RetireGCPManagedInstanceGroup(project, scope, name string) error
	// SetGCPManagedInstanceGroup records without any check that the managed group
	// exists, or that it is gone and its name is free.
	SetGCPManagedInstanceGroup(project, scope, name string, exists bool)
}

// GCPInstanceGroupMemberStore is an OPTIONAL capability implemented only by the
// GCP load-balancer provider. It changes the instances of an unmanaged instance
// group (compute.instanceGroups addInstances and removeInstances).
type GCPInstanceGroupMemberStore interface {
	// UpdateGCPInstanceGroupMembers applies mutate to the stored group as
	// UpdateGCPResource does. A managed instance group is an InvalidArgument: its
	// manager owns the instances. regional says that scope was given as a region.
	UpdateGCPInstanceGroupMembers(
		ctx context.Context, collection, scope, name string, regional bool, mutate func(*GCPResource),
	) error
}

// GCPBackendGroupChecker is an OPTIONAL capability implemented only by the GCP
// load-balancer provider. It checks the group a backend names before the backend
// service is stored; the store checks it again.
type GCPBackendGroupChecker interface {
	// CheckGCPBackendGroup returns InvalidArgument when group, the reference of the
	// backend at index, names an instance or network endpoint group that does not
	// exist in the project ctx addresses. Any other reference is accepted.
	CheckGCPBackendGroup(ctx context.Context, index int, group string) error
}
