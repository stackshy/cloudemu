package frontdoor

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// CreateOrUpdateRoute validates r, applies the schema defaults and stores it
// under (rg, profile, endpoint, name) as a full replace. The parent endpoint must
// exist, r.OriginGroup must name an origin group in the same profile, and the
// route must not claim a domain+protocol+path another route on the endpoint
// already serves.
//
//nolint:gocritic // hugeParam: value carries maps copied defensively below.
func (m *Mock) CreateOrUpdateRoute(
	ctx context.Context, rg, profile, endpoint, name string, r driver.AzureFrontDoorRoute,
) (*driver.AzureFrontDoorRoute, bool, error) {
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door route name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ep, ok := m.endpoints.Get(childKey(rg, profile, endpoint))
	if !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", endpoint)
	}

	existing, existed := m.routes.Get(grandchildKey(rg, profile, endpoint, name))

	var prev *driver.AzureFrontDoorRoute
	if existed {
		prev = &existing
	}

	group, err := routeOriginGroup(ctx, &ep, &r)
	if err != nil {
		return nil, false, err
	}

	out, err := m.writeRouteLocked(&ep, prev, name, group, cloneTree(r.Properties))
	if err != nil {
		return nil, false, err
	}

	return out, !existed, nil
}

// UpdateRoute overlays patch.Properties on the stored route (ARM PATCH) and
// re-validates the merged result, all under one lock. A non-empty
// origin group repoints the route; an empty one keeps the stored group.
//
//nolint:gocritic // hugeParam: value carries maps copied defensively below.
func (m *Mock) UpdateRoute(
	ctx context.Context, rg, profile, endpoint, name string, patch driver.AzureFrontDoorRoute,
) (*driver.AzureFrontDoorRoute, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.routes.Get(grandchildKey(rg, profile, endpoint, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door route %q not found", name)
	}

	ep, ok := m.endpoints.Get(childKey(rg, profile, endpoint))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", endpoint)
	}

	originGroup, err := routeOriginGroup(ctx, &ep, &patch)
	if err != nil {
		return nil, err
	}

	if originGroup == "" {
		originGroup = existing.OriginGroup
	}

	props := overlay(existing.Properties, patch.Properties)

	// A null path list would leave a route that serves nothing, so it changes nothing.
	if props[patternsToMatchKey] == nil {
		props[patternsToMatchKey] = existing.Properties[patternsToMatchKey]
	}

	return m.writeRouteLocked(&ep, &existing, name, originGroup, props)
}

// routeOriginGroup returns the name of the origin group r asks for: OriginGroup,
// or the id in properties.originGroup. It is "" when r names none. The id must be
// one of an origin group in the profile of the route.
func routeOriginGroup(ctx context.Context, ep *driver.AzureFrontDoorEndpoint, r *driver.AzureFrontDoorRoute) (string, error) {
	raw := r.Properties[originGroupKey]
	if raw == nil {
		return r.OriginGroup, nil
	}

	ref, _ := raw.(map[string]any)

	id, _ := ref["id"].(string)
	if id == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "front door route properties.originGroup.id is required")
	}

	// /subscriptions/{s}/resourceGroups/{rg}/providers/Microsoft.Cdn/profiles/{p}/originGroups/{og}
	const sub, rg, profile, name, length = 1, 3, 7, 9, 10

	p := strings.Split(strings.Trim(id, "/"), "/")
	if len(p) != length || !strings.EqualFold(idgen.AzureID(p[sub], p[rg], "Microsoft.Cdn", "profiles", p[profile])+
		"/originGroups/"+p[name], "/"+strings.Join(p, "/")) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "front door route originGroup id %q is not an origin group id", id)
	}

	if !strings.EqualFold(p[sub], scope.SubscriptionOr(ctx, p[sub])) || !strings.EqualFold(p[rg], ep.ResourceGroup) ||
		!strings.EqualFold(p[profile], ep.Profile) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "front door route originGroup %q must belong to profile %q", id, ep.Profile)
	}

	if r.OriginGroup != "" && !strings.EqualFold(r.OriginGroup, p[name]) {
		return "", cerrors.Newf(cerrors.InvalidArgument, "front door route names two origin groups, %q and %q", r.OriginGroup, p[name])
	}

	return p[name], nil
}

// writeRouteLocked validates and defaults props, resolves the origin group,
// refuses a domain/protocol/path conflict and stores the route. prev is the
// stored route being replaced, or nil on create. Callers hold m.mu.
func (m *Mock) writeRouteLocked(
	ep *driver.AzureFrontDoorEndpoint, prev *driver.AzureFrontDoorRoute, name, originGroup string,
	props map[string]any,
) (*driver.AzureFrontDoorRoute, error) {
	if props == nil {
		props = map[string]any{}
	}

	if originGroup == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "front door route properties.originGroup is required")
	}

	dropKeys(props, provisioningStateKey, deploymentStatusKey, endpointNameKey, originGroupKey)

	if err := validateRoute(props); err != nil {
		return nil, err
	}

	group, ok := m.originGroups.Get(childKey(ep.ResourceGroup, ep.Profile, originGroup))
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"front door route references origin group %q, which does not exist in profile %q", originGroup, ep.Profile)
	}

	applyRouteDefaults(props)

	if err := m.checkRouteConflict(ep, name, props); err != nil {
		return nil, err
	}

	stored := driver.AzureFrontDoorRoute{
		Name:          name,
		ResourceGroup: ep.ResourceGroup,
		Profile:       ep.Profile,
		Endpoint:      ep.Name,
		OriginGroup:   group.Name,
		Properties:    props,
		ETag:          idgen.UUID(),
	}

	if prev != nil {
		stored.Name = prev.Name
	}

	m.routes.Set(grandchildKey(ep.ResourceGroup, ep.Profile, ep.Name, name), stored)

	out := stored.Clone()

	return &out, nil
}

// checkRouteConflict returns FailedPrecondition when another route on ep already
// serves one of the (domain, protocol, path) combinations props claims: Azure
// requires that combination to be unique per route. The only domain cloudemu
// models is the endpoint's default domain (linkToDefaultDomain), since custom
// domain references are refused. Callers hold m.mu.
func (m *Mock) checkRouteConflict(ep *driver.AzureFrontDoorEndpoint, name string, props map[string]any) error {
	mine := routeClaims(props)
	if len(mine) == 0 {
		return nil
	}

	for _, other := range m.routes.SortedValues() {
		if !sameParent(other.ResourceGroup, other.Profile, other.Endpoint, ep.ResourceGroup, ep.Profile, ep.Name) ||
			strings.EqualFold(other.Name, name) {
			continue
		}

		for _, claim := range routeClaimList(other.Properties) {
			if _, clash := mine[claim]; clash {
				return cerrors.Newf(cerrors.FailedPrecondition, "%s Route %q already serves %s.",
					routeConflictMsg, other.Name, claim)
			}
		}
	}

	return nil
}

// routeClaims is the set form of routeClaimList.
func routeClaims(props map[string]any) map[string]struct{} {
	list := routeClaimList(props)
	out := make(map[string]struct{}, len(list))

	for _, c := range list {
		out[c] = struct{}{}
	}

	return out
}

// routeClaimList is the "domain protocol path" combinations a defaulted route
// serves, in a stable order. Paths compare case-insensitively.
func routeClaimList(props map[string]any) []string {
	if s, _ := props[linkToDefaultDomainKey].(string); !strings.EqualFold(s, stateEnabled) {
		return nil
	}

	protocols := stringList(props[supportedProtocolsKey])
	patterns := stringList(props[patternsToMatchKey])
	out := make([]string, 0, len(protocols)*len(patterns))

	for _, proto := range protocols {
		for _, path := range patterns {
			out = append(out, "default domain, "+strings.ToLower(proto)+", "+strings.ToLower(path))
		}
	}

	return out
}

// GetRoute returns the stored route.
func (m *Mock) GetRoute(_ context.Context, rg, profile, endpoint, name string) (*driver.AzureFrontDoorRoute, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.routes.Get(grandchildKey(rg, profile, endpoint, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door route %q not found", name)
	}

	out := r.Clone()

	return &out, nil
}

// DeleteRoute removes the stored route.
func (m *Mock) DeleteRoute(ctx context.Context, rg, profile, endpoint, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Cdn/profiles/afdEndpoints/routes", profile, endpoint, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.routes.Delete(grandchildKey(rg, profile, endpoint, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door route %q not found", name)
	}

	return nil
}

// ListRoutes returns the routes under (rg, profile, endpoint).
//
//nolint:dupl // parallel to ListOrigins over distinct grandchild types and stores.
func (m *Mock) ListRoutes(_ context.Context, rg, profile, endpoint string) ([]driver.AzureFrontDoorRoute, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.endpoints.Has(childKey(rg, profile, endpoint)) {
		return nil, cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", endpoint)
	}

	all := m.routes.SortedValues()
	out := make([]driver.AzureFrontDoorRoute, 0, len(all))

	for i := range all {
		if sameParent(all[i].ResourceGroup, all[i].Profile, all[i].Endpoint, rg, profile, endpoint) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// routeReferencing returns the name of the first route in (rg, profile) that
// forwards to originGroup, or "" when none does. Callers hold m.mu.
func (m *Mock) routeReferencing(rg, profile, originGroup string) string {
	for _, r := range m.routes.SortedValues() {
		if sameParent(r.ResourceGroup, r.Profile, r.OriginGroup, rg, profile, originGroup) {
			return r.Name
		}
	}

	return ""
}

// purgeRoutes deletes every route under (rg, profile, endpoint). An empty
// endpoint matches every route in the profile. Callers hold m.mu.
func (m *Mock) purgeRoutes(rg, profile, endpoint string) {
	for _, r := range m.routes.SortedValues() {
		if !strings.EqualFold(r.ResourceGroup, rg) || !strings.EqualFold(r.Profile, profile) {
			continue
		}

		if endpoint == "" || strings.EqualFold(r.Endpoint, endpoint) {
			m.routes.Delete(grandchildKey(r.ResourceGroup, r.Profile, r.Endpoint, r.Name))
		}
	}
}

// validateRoute applies the schema's checks to a route: the enums, the
// supportedProtocols list and the patternsToMatch prefix, each only when
// supplied. It also refuses customDomains and ruleSets references: cloudemu does
// not model either resource, so no such reference can resolve.
func validateRoute(props map[string]any) error {
	enums := []struct {
		key     string
		allowed []string
	}{
		{forwardingProtocolKey, []string{"HttpOnly", "HttpsOnly", forwardMatchRequest}},
		{httpsRedirectKey, []string{stateEnabled, stateDisabled}},
		{linkToDefaultDomainKey, []string{stateEnabled, stateDisabled}},
		{enabledStateKey, []string{stateEnabled, stateDisabled}},
	}

	for _, e := range enums {
		if err := checkEnum(props, "route", e.key, e.allowed); err != nil {
			return err
		}
	}

	allowed := []string{protocolHTTP, protocolHTTPS}

	if err := eachString(props, supportedProtocolsKey, func(s string) bool { return containsFold(allowed, s) },
		"front door route properties.supportedProtocols entries must be Http or Https"); err != nil {
		return err
	}

	if err := eachString(props, patternsToMatchKey, func(s string) bool { return strings.HasPrefix(s, "/") },
		"front door route properties.patternsToMatch entries must start with /"); err != nil {
		return err
	}

	for _, key := range []string{customDomainsKey, ruleSetsKey} {
		if err := refuseUnmodeledRefs(props, key); err != nil {
			return err
		}
	}

	return nil
}

// refuseUnmodeledRefs rejects a non-empty reference list under key.
func refuseUnmodeledRefs(props map[string]any, key string) error {
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}

	list, isList := v.([]any)
	if !isList {
		return cerrors.Newf(cerrors.InvalidArgument, "front door route properties.%s must be a list", key)
	}

	if len(list) == 0 {
		return nil
	}

	id := ""
	if ref, isMap := list[0].(map[string]any); isMap {
		id, _ = ref["id"].(string)
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"front door route properties.%s references %q, which does not exist (cloudemu does not model %s yet)",
		key, id, key)
}

// applyRouteDefaults fills the schema defaults for omitted route fields:
// forwardingProtocol MatchRequest, httpsRedirect and linkToDefaultDomain
// Disabled, supportedProtocols [Http, Https]; enabledState is reported as
// Enabled.
func applyRouteDefaults(props map[string]any) {
	setDefault(props, forwardingProtocolKey, forwardMatchRequest)
	setDefault(props, httpsRedirectKey, stateDisabled)
	setDefault(props, linkToDefaultDomainKey, stateDisabled)
	setDefault(props, supportedProtocolsKey, []any{protocolHTTP, protocolHTTPS})
	setDefault(props, enabledStateKey, stateEnabled)
}
