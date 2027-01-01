// Package frontdoor provides an in-memory implementation of the Azure Front Door
// Standard/Premium (Microsoft.Cdn/profiles) store, its two independently-
// addressable child types (afdEndpoints, originGroups) and their grandchildren
// (routes under an endpoint, origins under an origin group). Each type is stored
// natively; profiles are keyed by (resourceGroup, name) and children by
// (resourceGroup, profile, name), matching ARM addressing. Deleting a profile
// cascades to its children and grandchildren.
package frontdoor

import (
	"context"
	"maps"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
)

// Compile-time check that Mock implements the Azure Front Door store.
var _ driver.AzureFrontDoorProfiles = (*Mock)(nil)

// Mock is an in-memory Azure Front Door store: a parent profile store, two
// child stores (endpoints, origin groups) and two grandchild stores (origins,
// routes). Each memstore is individually thread-safe; mu serializes the
// operations that check or cascade across stores (parent-exists checks, the
// route-to-origin-group reference, cascading deletes) so they are atomic.
type Mock struct {
	containers.Reporter

	mu           sync.RWMutex
	profiles     *memstore.Store[driver.AzureFrontDoorProfile]
	endpoints    *memstore.Store[driver.AzureFrontDoorEndpoint]
	originGroups *memstore.Store[driver.AzureFrontDoorOriginGroup]
	origins      *memstore.Store[driver.AzureFrontDoorOrigin]
	routes       *memstore.Store[driver.AzureFrontDoorRoute]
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
		origins:      memstore.New[driver.AzureFrontDoorOrigin](counted),
		routes:       memstore.New[driver.AzureFrontDoorRoute](counted),
		opts:         opts,
	}
}

// profileKey keys the profile store by (resourceGroup, name). ARM names are
// case-insensitive, so the key is lower-cased; the stored body preserves the
// original casing.
func profileKey(rg, name string) string {
	return strings.ToLower(rg) + "/" + strings.ToLower(name)
}

// childKey keys a child store by (resourceGroup, profile, name).
func childKey(rg, profile, name string) string {
	return strings.ToLower(rg) + "/" + strings.ToLower(profile) + "/" + strings.ToLower(name)
}

// CreateOrUpdateProfile stores p as a full replace and reports whether it did not
// previously exist.
//
//nolint:gocritic // hugeParam: value carries maps copied defensively below.
func (m *Mock) CreateOrUpdateProfile(
	_ context.Context, rg, name string, p driver.AzureFrontDoorProfile,
) (*driver.AzureFrontDoorProfile, bool, error) {
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door profile name is required")
	}

	_, existed := m.profiles.Get(profileKey(rg, name))

	stored := p.Clone()
	stored.Name = name
	stored.ResourceGroup = rg

	m.profiles.Set(profileKey(rg, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

const originResponseTimeoutKey = "originResponseTimeoutSeconds"

// GetProfile returns the stored profile.
func (m *Mock) GetProfile(_ context.Context, rg, name string) (*driver.AzureFrontDoorProfile, error) {
	p, ok := m.profiles.Get(profileKey(rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", name)
	}

	out := p.Clone()

	return &out, nil
}

// UpdateProfile applies a partial update (tags and/or originResponseTimeoutSeconds)
// to an existing profile in one atomic step.
func (m *Mock) UpdateProfile(
	_ context.Context, rg, name string, upd driver.AzureFrontDoorProfileUpdate,
) (*driver.AzureFrontDoorProfile, error) {
	var out driver.AzureFrontDoorProfile

	found, err := m.profiles.Mutate(profileKey(rg, name), func(p *driver.AzureFrontDoorProfile) error {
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

// DeleteProfile removes the profile and cascades to its endpoints, origin
// groups, origins and routes.
func (m *Mock) DeleteProfile(ctx context.Context, rg, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Cdn/profiles", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.profiles.Delete(profileKey(rg, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door profile %q not found", name)
	}

	m.purgeChildren(rg, name)

	return nil
}

// purgeChildren deletes every endpoint, origin group, origin and route under
// (rg, profile). Callers hold m.mu.
func (m *Mock) purgeChildren(rg, profile string) {
	m.purgeRoutes(rg, profile, "")
	m.purgeOrigins(rg, profile, "")

	for _, e := range m.endpoints.SortedValues() {
		if strings.EqualFold(e.ResourceGroup, rg) && strings.EqualFold(e.Profile, profile) {
			m.endpoints.Delete(childKey(e.ResourceGroup, e.Profile, e.Name))
		}
	}

	for _, g := range m.originGroups.SortedValues() {
		if strings.EqualFold(g.ResourceGroup, rg) && strings.EqualFold(g.Profile, profile) {
			m.originGroups.Delete(childKey(g.ResourceGroup, g.Profile, g.Name))
		}
	}
}

// ListProfiles returns the profiles in rg, or all when rg is empty.
func (m *Mock) ListProfiles(_ context.Context, rg string) ([]driver.AzureFrontDoorProfile, error) {
	all := m.profiles.SortedValues()

	out := make([]driver.AzureFrontDoorProfile, 0, len(all))

	for i := range all {
		if rg != "" && !strings.EqualFold(all[i].ResourceGroup, rg) {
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
	_ context.Context, rg, profile, name string, e driver.AzureFrontDoorEndpoint,
) (*driver.AzureFrontDoorEndpoint, bool, error) {
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door endpoint name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.profiles.Has(profileKey(rg, profile)) {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", profile)
	}

	_, existed := m.endpoints.Get(childKey(rg, profile, name))

	stored := e.Clone()
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Profile = profile

	m.endpoints.Set(childKey(rg, profile, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// GetEndpoint returns the stored endpoint.
func (m *Mock) GetEndpoint(_ context.Context, rg, profile, name string) (*driver.AzureFrontDoorEndpoint, error) {
	e, ok := m.endpoints.Get(childKey(rg, profile, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", name)
	}

	out := e.Clone()

	return &out, nil
}

// DeleteEndpoint removes the stored endpoint and cascades to its routes.
func (m *Mock) DeleteEndpoint(ctx context.Context, rg, profile, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Cdn/profiles/afdEndpoints", profile, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.endpoints.Delete(childKey(rg, profile, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door endpoint %q not found", name)
	}

	m.purgeRoutes(rg, profile, name)

	return nil
}

// ListEndpoints returns the endpoints under (rg, profile).
func (m *Mock) ListEndpoints(_ context.Context, rg, profile string) ([]driver.AzureFrontDoorEndpoint, error) {
	all := m.endpoints.SortedValues()

	out := make([]driver.AzureFrontDoorEndpoint, 0, len(all))

	for i := range all {
		if strings.EqualFold(all[i].ResourceGroup, rg) && strings.EqualFold(all[i].Profile, profile) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// CreateOrUpdateOriginGroup stores g under (rg, profile, name) as a full replace.
//
//nolint:dupl // parallel to CreateOrUpdateEndpoint over distinct child types and stores.
func (m *Mock) CreateOrUpdateOriginGroup(
	_ context.Context, rg, profile, name string, g driver.AzureFrontDoorOriginGroup,
) (*driver.AzureFrontDoorOriginGroup, bool, error) {
	if name == "" {
		return nil, false, cerrors.New(cerrors.InvalidArgument, "front door origin group name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.profiles.Has(profileKey(rg, profile)) {
		return nil, false, cerrors.Newf(cerrors.NotFound, "front door profile %q not found", profile)
	}

	_, existed := m.originGroups.Get(childKey(rg, profile, name))

	stored := g.Clone()
	stored.Name = name
	stored.ResourceGroup = rg
	stored.Profile = profile

	m.originGroups.Set(childKey(rg, profile, name), stored)

	out := stored.Clone()

	return &out, !existed, nil
}

// GetOriginGroup returns the stored origin group.
func (m *Mock) GetOriginGroup(_ context.Context, rg, profile, name string) (*driver.AzureFrontDoorOriginGroup, error) {
	g, ok := m.originGroups.Get(childKey(rg, profile, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", name)
	}

	out := g.Clone()

	return &out, nil
}

// DeleteOriginGroup removes the stored origin group and cascades to its origins.
// Like Azure, it refuses (FailedPrecondition, ARM 400 BadRequest) while a route
// in the profile still forwards to the group.
func (m *Mock) DeleteOriginGroup(ctx context.Context, rg, profile, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", rg, "Microsoft.Cdn/profiles/originGroups", profile, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.originGroups.Has(childKey(rg, profile, name)) {
		return cerrors.Newf(cerrors.NotFound, "front door origin group %q not found", name)
	}

	if route := m.routeReferencing(rg, profile, name); route != "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"front door origin group %q is in use by route %q; delete or repoint the route first", name, route)
	}

	m.originGroups.Delete(childKey(rg, profile, name))
	m.purgeOrigins(rg, profile, name)

	return nil
}

// ListOriginGroups returns the origin groups under (rg, profile).
func (m *Mock) ListOriginGroups(_ context.Context, rg, profile string) ([]driver.AzureFrontDoorOriginGroup, error) {
	all := m.originGroups.SortedValues()

	out := make([]driver.AzureFrontDoorOriginGroup, 0, len(all))

	for i := range all {
		if strings.EqualFold(all[i].ResourceGroup, rg) && strings.EqualFold(all[i].Profile, profile) {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}
