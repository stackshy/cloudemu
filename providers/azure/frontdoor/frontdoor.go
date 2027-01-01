// Package frontdoor provides an in-memory implementation of the Azure Front Door
// Standard/Premium (Microsoft.Cdn/profiles) store and its two independently-
// addressable child types (afdEndpoints, originGroups). Each type is stored
// natively; profiles are keyed by (resourceGroup, name) and children by
// (resourceGroup, profile, name), matching ARM addressing. Deleting a profile
// cascades to its children.
package frontdoor

import (
	"context"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements the Azure Front Door store.
var _ driver.AzureFrontDoorProfiles = (*Mock)(nil)

// Mock is an in-memory Azure Front Door store: a parent profile store plus two
// child stores (endpoints, origin groups).
type Mock struct {
	containers.Reporter

	profiles     *memstore.Store[driver.AzureFrontDoorProfile]
	endpoints    *memstore.Store[driver.AzureFrontDoorEndpoint]
	originGroups *memstore.Store[driver.AzureFrontDoorOriginGroup]
	opts         *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Front Door mock with the given options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		profiles:     memstore.New[driver.AzureFrontDoorProfile](counted),
		endpoints:    memstore.New[driver.AzureFrontDoorEndpoint](counted),
		originGroups: memstore.New[driver.AzureFrontDoorOriginGroup](counted),
		opts:         opts,
	}
}

// profileKey keys the profile store by (resourceGroup, name). ARM names are
// case-insensitive, so the key is lower-cased; the stored body preserves the
// original casing.
func profileKey(sub, rg, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// childKey keys a child store by (resourceGroup, profile, name).
func childKey(sub, rg, profile, name string) string {
	return scope.ARMKey(sub, strings.ToLower(rg)+"/"+strings.ToLower(profile)+"/"+strings.ToLower(name))
}

// sub is the subscription of the call about (rg, name), see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, rg, name string) string {
	return scope.SubscriptionHolding(ctx, m.profiles, m.opts.AccountID, strings.ToLower(rg)+"/"+strings.ToLower(name))
}

// CreateOrUpdateProfile stores p as a full replace and reports whether it did not
// previously exist.
//
//nolint:gocritic // hugeParam: value carries maps copied defensively below.
func (m *Mock) CreateOrUpdateProfile(
	ctx context.Context, rg, name string, p driver.AzureFrontDoorProfile,
) (*driver.AzureFrontDoorProfile, bool, error) {
	sub := m.sub(ctx, rg, name)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door profile name is required")
	}

	_, existed := m.profiles.Get(profileKey(sub, rg, name))

	stored := p.Clone()
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub

	m.profiles.Set(profileKey(sub, rg, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

const originResponseTimeoutKey = "originResponseTimeoutSeconds"

// GetProfile returns the stored profile.
func (m *Mock) GetProfile(ctx context.Context, rg, name string) (*driver.AzureFrontDoorProfile, error) {
	sub := m.sub(ctx, rg, name)
	p, ok := m.profiles.Get(profileKey(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", name)
	}

	out := p.Clone()

	return &out, nil
}

// UpdateProfile applies a partial update (tags and/or originResponseTimeoutSeconds)
// to an existing profile in one atomic step.
func (m *Mock) UpdateProfile(
	ctx context.Context, rg, name string, upd driver.AzureFrontDoorProfileUpdate,
) (*driver.AzureFrontDoorProfile, error) {
	sub := m.sub(ctx, rg, name)
	var out driver.AzureFrontDoorProfile

	found, err := m.profiles.Mutate(profileKey(sub, rg, name), func(p *driver.AzureFrontDoorProfile) error {
		if upd.Tags != nil {
			p.Tags = maps.Clone(upd.Tags)
		}

		if upd.OriginResponseTimeoutSeconds != nil {
			props := maps.Clone(p.OtherProps)
			if props == nil {
				props = make(map[string]any, 1)
			}

			props[originResponseTimeoutKey] = *upd.OriginResponseTimeoutSeconds
			p.OtherProps = props
		}

		out = p.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", name)
	}

	return &out, nil
}

// DeleteProfile removes the profile and cascades to its endpoints and origin
// groups.
func (m *Mock) DeleteProfile(ctx context.Context, rg, name string) (err error) {
	sub := m.sub(ctx, rg, name)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Cdn/profiles", name)

	if !m.profiles.Delete(profileKey(sub, rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door profile %q not found", name)
	}

	m.purgeChildren(sub, rg, name)

	return nil
}

// purgeChildren deletes every endpoint and origin group under (rg, profile).
func (m *Mock) purgeChildren(sub, rg, profile string) {
	for _, e := range m.endpoints.SortedValues() {
		if inProfile(e.Subscription, e.ResourceGroup, e.Profile, sub, rg, profile) {
			m.endpoints.Delete(childKey(sub, e.ResourceGroup, e.Profile, e.Name))
		}
	}

	for _, g := range m.originGroups.SortedValues() {
		if inProfile(g.Subscription, g.ResourceGroup, g.Profile, sub, rg, profile) {
			m.originGroups.Delete(childKey(sub, g.ResourceGroup, g.Profile, g.Name))
		}
	}
}

// ListProfiles returns the profiles in rg, or all when rg is empty.
func (m *Mock) ListProfiles(ctx context.Context, rg string) ([]driver.AzureFrontDoorProfile, error) {
	all := m.profiles.SortedValues()

	out := make([]driver.AzureFrontDoorProfile, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) || !scope.Lists(ctx, all[i].Subscription) {
			continue
		}

		out = append(out, all[i].Clone())
	}

	return out, nil
}

// CreateOrUpdateEndpoint stores e under (rg, profile, name) as a full replace.
//
//nolint:gocritic,dupl // hugeParam: maps copied below; parallel to CreateOrUpdateOriginGroup over distinct types.
func (m *Mock) CreateOrUpdateEndpoint(
	ctx context.Context, rg, profile, name string, e driver.AzureFrontDoorEndpoint,
) (*driver.AzureFrontDoorEndpoint, bool, error) {
	sub := m.sub(ctx, rg, profile)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door endpoint name is required")
	}

	if !m.profiles.Has(profileKey(sub, rg, profile)) {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", profile)
	}

	_, existed := m.endpoints.Get(childKey(sub, rg, profile, name))

	stored := e.Clone()
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub
	stored.Profile = profile

	m.endpoints.Set(childKey(sub, rg, profile, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// GetEndpoint returns the stored endpoint.
func (m *Mock) GetEndpoint(ctx context.Context, rg, profile, name string) (*driver.AzureFrontDoorEndpoint, error) {
	sub := m.sub(ctx, rg, profile)
	e, ok := m.endpoints.Get(childKey(sub, rg, profile, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", name)
	}

	out := e.Clone()

	return &out, nil
}

// DeleteEndpoint removes the stored endpoint.
func (m *Mock) DeleteEndpoint(ctx context.Context, rg, profile, name string) (err error) {
	sub := m.sub(ctx, rg, profile)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Cdn/profiles/afdEndpoints", profile, name)

	if !m.endpoints.Delete(childKey(sub, rg, profile, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", name)
	}

	return nil
}

// ListEndpoints returns the endpoints under (rg, profile).
func (m *Mock) ListEndpoints(ctx context.Context, rg, profile string) ([]driver.AzureFrontDoorEndpoint, error) {
	sub := m.sub(ctx, rg, profile)

	return childrenOf(m.endpoints, func(v *driver.AzureFrontDoorEndpoint) bool {
		return inProfile(v.Subscription, v.ResourceGroup, v.Profile, sub, rg, profile)
	}, (*driver.AzureFrontDoorEndpoint).Clone), nil
}

// CreateOrUpdateOriginGroup stores g under (rg, profile, name) as a full replace.
//
//nolint:gocritic // g matches the driver interface signature.
func (m *Mock) CreateOrUpdateOriginGroup(
	ctx context.Context, rg, profile, name string, g driver.AzureFrontDoorOriginGroup,
) (*driver.AzureFrontDoorOriginGroup, bool, error) {
	sub := m.sub(ctx, rg, profile)
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door origin group name is required")
	}

	if !m.profiles.Has(profileKey(sub, rg, profile)) {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", profile)
	}

	_, existed := m.originGroups.Get(childKey(sub, rg, profile, name))

	stored := g.Clone()
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Subscription = sub
	stored.Profile = profile

	m.originGroups.Set(childKey(sub, rg, profile, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// GetOriginGroup returns the stored origin group.
func (m *Mock) GetOriginGroup(ctx context.Context, rg, profile, name string) (*driver.AzureFrontDoorOriginGroup, error) {
	sub := m.sub(ctx, rg, profile)
	g, ok := m.originGroups.Get(childKey(sub, rg, profile, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", name)
	}

	out := g.Clone()

	return &out, nil
}

// DeleteOriginGroup removes the stored origin group.
func (m *Mock) DeleteOriginGroup(ctx context.Context, rg, profile, name string) (err error) {
	sub := m.sub(ctx, rg, profile)
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.Cdn/profiles/originGroups", profile, name)

	if !m.originGroups.Delete(childKey(sub, rg, profile, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", name)
	}

	return nil
}

// ListOriginGroups returns the origin groups under (rg, profile).
func (m *Mock) ListOriginGroups(ctx context.Context, rg, profile string) ([]driver.AzureFrontDoorOriginGroup, error) {
	sub := m.sub(ctx, rg, profile)

	return childrenOf(m.originGroups, func(v *driver.AzureFrontDoorOriginGroup) bool {
		return inProfile(v.Subscription, v.ResourceGroup, v.Profile, sub, rg, profile)
	}, (*driver.AzureFrontDoorOriginGroup).Clone), nil
}

// inProfile reports whether a child stored with the first three values belongs to
// the profile the last three name.
func inProfile(haveSub, haveRG, haveProfile, sub, rg, profile string) bool {
	return strings.EqualFold(haveSub, sub) && strings.EqualFold(haveRG, rg) && strings.EqualFold(haveProfile, profile)
}

// childrenOf returns copies of the stored children that match accepts.
func childrenOf[T any](store *memstore.Store[T], match func(*T) bool, clone func(*T) T) []T {
	all := store.SortedValues()
	out := make([]T, 0, len(all))

	for i := range all {
		if match(&all[i]) {
			out = append(out, clone(&all[i]))
		}
	}

	return out
}
