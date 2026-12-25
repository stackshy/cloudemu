package loadbalancer

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// migReader is the optional compute capability that exposes managed instance
// groups so their backing instanceGroups resources resolve live without
// duplicating state in the load balancer store.
type migReader interface {
	GetInstanceGroupManagerGCP(project, scope, name string) (gcecompute.InstanceGroupManager, bool)
	ListInstanceGroupManagersGCP(project, scope string) []gcecompute.InstanceGroupManager
	AllInstanceGroupManagersGCP(project string) []gcecompute.InstanceGroupManager
}

func (h *Handler) migReader() (migReader, bool) {
	mr, ok := h.compute.(migReader)

	return mr, ok
}

func isInstanceGroupCollection(collection string) bool {
	return collection == resourceInstanceGroups || collection == resourceRegionInstanceGroups
}

func collectionForScope(scope string) string {
	if scope == gcprest.ScopeRegions {
		return resourceRegionInstanceGroups
	}

	return resourceInstanceGroups
}

// LockInstanceGroups serializes instance-group namespace checks and
// backend-service reference checks against group deletion.
func (h *Handler) LockInstanceGroups() { h.groupMu.Lock() }

// UnlockInstanceGroups releases the lock acquired by LockInstanceGroups.
func (h *Handler) UnlockInstanceGroups() { h.groupMu.Unlock() }

// InstanceGroupExists reports whether an unmanaged instance group with the
// given project, scope ("zones" or "regions"), scopeName and name exists.
func (h *Handler) InstanceGroupExists(ctx context.Context, project, scope, scopeName, name string) bool {
	store, ok := h.gcpStore()
	if !ok {
		return false
	}

	scopedCtx := projectctx.WithProject(ctx, project)
	if _, err := store.GetGCPResource(scopedCtx, collectionForScope(scope), scopeName, name); err == nil {
		return true
	}

	// Regional unmanaged groups can also be stored under instanceGroups.
	if scope == gcprest.ScopeRegions {
		_, err := store.GetGCPResource(scopedCtx, resourceInstanceGroups, scopeName, name)
		return err == nil
	}

	return false
}

func migMatchesScope(igm *gcecompute.InstanceGroupManager, scopeType, collection string) bool {
	if scopeType == gcprest.ScopeRegions || collection == resourceRegionInstanceGroups {
		return igm.Region != ""
	}

	return igm.Zone != ""
}

func (h *Handler) getManagedInstanceGroup(
	ctx context.Context, scopeType, collection, scopeName, name string,
) (gcecompute.InstanceGroupManager, bool) {
	mr, ok := h.migReader()
	if !ok || !isInstanceGroupCollection(collection) {
		return gcecompute.InstanceGroupManager{}, false
	}

	igm, found := mr.GetInstanceGroupManagerGCP(projectctx.ProjectOr(ctx, ""), scopeName, name)
	if !found || !migMatchesScope(&igm, scopeType, collection) {
		return gcecompute.InstanceGroupManager{}, false
	}

	return igm, true
}

// InstanceGroupUser returns the name of a backend service whose backends include
// the zonal or regional instance group, or "" when none does.
func (h *Handler) InstanceGroupUser(ctx context.Context, project, scope, scopeName, name string) string {
	return h.backendServiceRefGroup(projectctx.WithProject(ctx, project), gcprest.ResourcePath{
		Project: project, Scope: scope, ScopeName: scopeName, ResourceType: collectionForScope(scope), ResourceName: name,
	})
}

func (h *Handler) managedInstanceGroupExists(ctx context.Context, collection, scopeName, name string) bool {
	_, found := h.getManagedInstanceGroup(ctx, "", collection, scopeName, name)

	return found
}

// managedInstanceGroupJSON renders a MIG as its backing compute#instanceGroup
// resource whose size tracks targetSize live.
//
//nolint:gocritic // rp is a request-scoped value
func managedInstanceGroupJSON(igm *gcecompute.InstanceGroupManager, rp gcprest.ResourcePath, host string) map[string]any {
	scope, scopeName := gcprest.ScopeZones, igm.Zone
	if igm.Zone == "" {
		scope, scopeName = gcprest.ScopeRegions, igm.Region
	}

	out := map[string]any{
		"kind":              resourceKind[resourceInstanceGroups],
		"id":                numericID(scopeName + "/" + igm.Name),
		"name":              igm.Name,
		"creationTimestamp": igm.CreatedAt,
		"size":              igm.TargetSize,
		"selfLink":          gcprest.SelfLink(host, rp.Project, scope, scopeName, resourceInstanceGroups, igm.Name),
	}
	if scope == gcprest.ScopeRegions {
		out["region"] = host + "/compute/v1/projects/" + rp.Project + "/regions/" + scopeName
	} else {
		out["zone"] = host + "/compute/v1/projects/" + rp.Project + "/zones/" + scopeName
	}

	return out
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listManagedInstanceGroupItems(ctx context.Context, rp gcprest.ResourcePath, host string) []map[string]any {
	mr, ok := h.migReader()
	if !ok || !isInstanceGroupCollection(rp.ResourceType) {
		return nil
	}

	igms := mr.ListInstanceGroupManagersGCP(projectctx.ProjectOr(ctx, rp.Project), scopeKeyOf(rp))
	out := make([]map[string]any, 0, len(igms))

	for i := range igms {
		if !migMatchesScope(&igms[i], rp.Scope, rp.ResourceType) {
			continue
		}

		out = append(out, managedInstanceGroupJSON(&igms[i], rp, host))
	}

	return out
}

func (h *Handler) aggregatedManagedInstanceGroupItems(project, host string) []gcplist.Scoped[map[string]any] {
	mr, ok := h.migReader()
	if !ok {
		return nil
	}

	igms := mr.AllInstanceGroupManagersGCP(project)
	out := make([]gcplist.Scoped[map[string]any], 0, len(igms))

	for i := range igms {
		scope := igms[i].Scope()
		path := scopedPath(project, scope, resourceInstanceGroups)
		out = append(out, gcplist.Scoped[map[string]any]{
			Scope: scopeSegment(scope),
			Item:  managedInstanceGroupJSON(&igms[i], path, host),
		})
	}

	return out
}
