package loadbalancer

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// migReader returns the compute capability that reads managed instance groups, so
// their instanceGroups resources are served live, without a second copy here.
func (h *Handler) migReader() (computedriver.GCPInstanceGroupManagerReader, bool) {
	mr, ok := h.compute.(computedriver.GCPInstanceGroupManagerReader)

	return mr, ok
}

func isInstanceGroupCollection(collection string) bool {
	return collection == resourceInstanceGroups || collection == resourceRegionInstanceGroups
}

// isRegionalGroup reports whether a scope type and collection address the
// instance groups of a region rather than of a zone.
func isRegionalGroup(scopeType, collection string) bool {
	return scopeType == gcprest.ScopeRegions || collection == resourceRegionInstanceGroups
}

func migMatchesScope(igm *computedriver.GCPInstanceGroupManager, scopeType, collection string) bool {
	if isRegionalGroup(scopeType, collection) {
		return igm.Region != ""
	}

	return igm.Zone != ""
}

func (h *Handler) getManagedInstanceGroup(
	ctx context.Context, scopeType, collection, scopeName, name string,
) (computedriver.GCPInstanceGroupManager, bool) {
	mr, ok := h.migReader()
	if !ok || !isInstanceGroupCollection(collection) {
		return computedriver.GCPInstanceGroupManager{}, false
	}

	igm, found := mr.GetInstanceGroupManagerGCP(projectctx.ProjectOr(ctx, ""), scopeName, name)
	if !found || !migMatchesScope(&igm, scopeType, collection) {
		return computedriver.GCPInstanceGroupManager{}, false
	}

	return igm, true
}

// managedInstanceGroupJSON renders a MIG as its backing compute#instanceGroup
// resource whose size tracks targetSize live.
//
//nolint:gocritic // rp is a request-scoped value
func managedInstanceGroupJSON(igm *computedriver.GCPInstanceGroupManager, rp gcprest.ResourcePath, host string) map[string]any {
	scope, scopeName := gcprest.ScopeZones, igm.Zone
	if igm.Zone == "" {
		scope, scopeName = gcprest.ScopeRegions, igm.Region
	}

	out := map[string]any{
		fieldKind:              resourceKind[resourceInstanceGroups],
		fieldID:                numericID(scopeName + "/" + igm.Name),
		fieldName:              igm.Name,
		fieldCreationTimestamp: igm.CreatedAt,
		"size":                 igm.TargetSize,
		fieldSelfLink:          gcprest.SelfLink(host, rp.Project, scope, scopeName, resourceInstanceGroups, igm.Name),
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
