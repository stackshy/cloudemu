package frontdoor

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
)

// CreateOrUpdateOrigin validates o, applies the schema defaults and stores it
// under (rg, profile, originGroup, name) as a full replace. The parent origin
// group must exist.
//
//nolint:gocritic // hugeParam: value carries maps copied defensively below.
func (m *Mock) CreateOrUpdateOrigin(
	_ context.Context, rg, profile, originGroup, name string, o driver.AzureFrontDoorOrigin,
) (*driver.AzureFrontDoorOrigin, bool, error) {
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door origin name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	group, ok := m.originGroups.Get(childKey(rg, profile, originGroup))
	if !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", originGroup)
	}

	existing, existed := m.origins.Get(grandchildKey(rg, profile, originGroup, name))

	var prev *driver.AzureFrontDoorOrigin
	if existed {
		prev = &existing
	}

	out, err := m.writeOriginLocked(&group, prev, name, cloneTree(o.Properties))
	if err != nil {
		return nil, false, err
	}

	return out, !existed, nil
}

// UpdateOrigin overlays the supplied top-level properties on the stored origin
// (ARM PATCH) and re-validates the merged result, all under one lock.
func (m *Mock) UpdateOrigin(
	_ context.Context, rg, profile, originGroup, name string, patch map[string]any,
) (*driver.AzureFrontDoorOrigin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.origins.Get(grandchildKey(rg, profile, originGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin %q not found", name)
	}

	group, ok := m.originGroups.Get(childKey(rg, profile, originGroup))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", originGroup)
	}

	return m.writeOriginLocked(&group, &existing, name, overlay(existing.Properties, patch))
}

// writeOriginLocked validates and defaults props, refuses disabling the last
// enabled origin of a routed group, and stores the origin. prev is the stored
// origin being replaced, or nil on create. Callers hold m.mu.
func (m *Mock) writeOriginLocked(
	group *driver.AzureFrontDoorOriginGroup, prev *driver.AzureFrontDoorOrigin, name string, props map[string]any,
) (*driver.AzureFrontDoorOrigin, error) {
	if props == nil {
		props = map[string]any{}
	}

	dropKeys(props, provisioningStateKey, deploymentStatusKey, originGroupNameKey)

	if err := validateOrigin(props); err != nil {
		return nil, err
	}

	applyOriginDefaults(props)

	if prev != nil && originEnabled(prev.Properties) && !originEnabled(props) {
		if err := m.checkNotLastEnabledOrigin(group, name); err != nil {
			return nil, err
		}
	}

	stored := driver.AzureFrontDoorOrigin{
		Name:          name,
		ResourceGroup: group.ResourceGroup,
		Profile:       group.Profile,
		OriginGroup:   group.Name,
		Properties:    props,
		ETag:          idgen.UUID(),
	}

	// ARM keeps the casing a resource was created with.
	if prev != nil {
		stored.Name = prev.Name
	}

	m.origins.Set(grandchildKey(group.ResourceGroup, group.Profile, group.Name, name), stored)

	out := stored.Clone()

	return &out, nil
}

// GetOrigin returns the stored origin.
func (m *Mock) GetOrigin(_ context.Context, rg, profile, originGroup, name string) (*driver.AzureFrontDoorOrigin, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	o, ok := m.origins.Get(grandchildKey(rg, profile, originGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin %q not found", name)
	}

	out := o.Clone()

	return &out, nil
}

// DeleteOrigin removes the stored origin. Like Azure, it refuses
// (FailedPrecondition) to remove the last enabled origin of a group a route
// still forwards to.
func (m *Mock) DeleteOrigin(ctx context.Context, rg, profile, originGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Cdn/profiles/originGroups/origins", profile, originGroup, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	key := grandchildKey(rg, profile, originGroup, name)

	o, ok := m.origins.Get(key)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "front door origin %q not found", name)
	}

	if originEnabled(o.Properties) {
		if group, found := m.originGroups.Get(childKey(rg, profile, originGroup)); found {
			if err := m.checkNotLastEnabledOrigin(&group, name); err != nil {
				return err
			}
		}
	}

	m.origins.Delete(key)

	return nil
}

// checkNotLastEnabledOrigin returns FailedPrecondition when group is referenced
// by a route and no enabled origin other than name would remain in it. Callers
// hold m.mu.
func (m *Mock) checkNotLastEnabledOrigin(group *driver.AzureFrontDoorOriginGroup, name string) error {
	route := m.routeReferencing(group.ResourceGroup, group.Profile, group.Name)
	if route == "" {
		return nil
	}

	for _, o := range m.origins.SortedValues() {
		if sameParent(o.ResourceGroup, o.Profile, o.OriginGroup, group.ResourceGroup, group.Profile, group.Name) &&
			!strings.EqualFold(o.Name, name) && originEnabled(o.Properties) {
			return nil
		}
	}

	return cerrors.Newf(cerrors.FailedPrecondition, "%s (origin group %q is used by route %q)",
		lastOriginMsg, group.Name, route)
}

// ListOrigins returns the origins under (rg, profile, originGroup).
//
//nolint:dupl // parallel to ListRoutes over distinct grandchild types and stores.
func (m *Mock) ListOrigins(_ context.Context, rg, profile, originGroup string) ([]driver.AzureFrontDoorOrigin, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.originGroups.Has(childKey(rg, profile, originGroup)) {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", originGroup)
	}

	all := m.origins.SortedValues()
	out := make([]driver.AzureFrontDoorOrigin, 0, len(all))

	for i := range all {
		if sameParent(all[i].ResourceGroup, all[i].Profile, all[i].OriginGroup, rg, profile, originGroup) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// purgeOrigins deletes every origin under (rg, profile, originGroup). An empty
// originGroup matches every origin in the profile. Callers hold m.mu.
func (m *Mock) purgeOrigins(rg, profile, originGroup string) {
	for _, o := range m.origins.SortedValues() {
		if !strings.EqualFold(o.ResourceGroup, rg) || !strings.EqualFold(o.Profile, profile) {
			continue
		}

		if originGroup == "" || strings.EqualFold(o.OriginGroup, originGroup) {
			m.origins.Delete(grandchildKey(o.ResourceGroup, o.Profile, o.OriginGroup, o.Name))
		}
	}
}

// validateOrigin applies the schema's checks to an origin: hostName is required
// (AFDOriginProperties.required), the ports, priority and weight must be integers
// in their ranges, enabledState is an enum and enforceCertificateNameCheck a
// boolean. Each optional key is checked only when supplied.
func validateOrigin(props map[string]any) error {
	if s, _ := props[hostNameKey].(string); s == "" {
		return cerrors.New(cerrors.InvalidArgument, "front door origin properties.hostName is required")
	}

	ranges := []struct {
		key      string
		min, max int64
	}{
		{httpPortKey, minPort, maxPort},
		{httpsPortKey, minPort, maxPort},
		{priorityKey, minPriority, maxPriority},
		{weightKey, minWeight, maxWeight},
	}

	for _, r := range ranges {
		if err := checkRange(props, r.key, r.min, r.max); err != nil {
			return err
		}
	}

	if v, ok := props[enforceCertNameCheckKey]; ok && v != nil {
		if _, isBool := v.(bool); !isBool {
			return cerrors.New(cerrors.InvalidArgument,
				"front door origin properties.enforceCertificateNameCheck must be a boolean")
		}
	}

	return checkEnum(props, "origin", enabledStateKey, []string{stateEnabled, stateDisabled})
}

// applyOriginDefaults fills the values Azure reports for omitted origin fields:
// httpPort 80, httpsPort 443 and enforceCertificateNameCheck true are the
// schema defaults; enabledState is reported as Enabled.
func applyOriginDefaults(props map[string]any) {
	setDefault(props, httpPortKey, defaultHTTPPort)
	setDefault(props, httpsPortKey, defaultHTTPSPort)
	setDefault(props, enforceCertNameCheckKey, true)
	setDefault(props, enabledStateKey, stateEnabled)
}

// originEnabled reports whether an origin's enabledState is not Disabled.
func originEnabled(props map[string]any) bool {
	s, _ := props[enabledStateKey].(string)

	return !strings.EqualFold(s, stateDisabled)
}
