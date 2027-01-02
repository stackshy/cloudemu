package vnet

import (
	"cmp"
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock implements the optional Azure metadata surface.
var _ driver.AzureNetworkMetadata = (*Mock)(nil)

// PutAzureVNetMetadata stores the Azure-only virtual-network fields (region and
// full address-prefix list) for the VPC with the given driver id. ResourceGUID
// is assigned on first write and preserved across every later PUT (a repeat
// ARM CreateOrUpdate is a full replace of the other fields, but the identity
// GUID must survive), matching how network interfaces preserve theirs. An
// address-prefix list left out is kept too.
//
//cloudemu:operation arm
func (m *Mock) PutAzureVNetMetadata(_ context.Context, id string, meta driver.AzureVNetMetadata) error {
	meta = cloneVNetMeta(meta)
	meta.ResourceGUID = generateGUID()

	if m.azureVNetMeta.SetIfAbsent(id, meta) {
		return nil
	}

	m.azureVNetMeta.Update(id, func(existing driver.AzureVNetMetadata) driver.AzureVNetMetadata {
		if existing.ResourceGUID != "" {
			meta.ResourceGUID = existing.ResourceGUID
		}

		if len(meta.AddressPrefixes) == 0 {
			meta.AddressPrefixes = existing.AddressPrefixes
		}

		return meta
	})

	return nil
}

// GetAzureVNetMetadata returns the stored Azure virtual-network metadata for id.
func (m *Mock) GetAzureVNetMetadata(_ context.Context, id string) (driver.AzureVNetMetadata, bool) {
	meta, ok := m.azureVNetMeta.Get(id)
	if !ok {
		return driver.AzureVNetMetadata{}, false
	}

	return cloneVNetMeta(meta), true
}

// DeleteAzureVNetMetadata drops the stored metadata for id (called when the VPC
// is deleted).
func (m *Mock) DeleteAzureVNetMetadata(_ context.Context, id string) {
	m.azureVNetMeta.Delete(id)
}

// PutAzureNSGMetadata stores the Azure-only security-group fields (region and
// custom security rules) for the security group with the given driver id.
// ResourceGUID is assigned on first write and preserved across every later
// PUT, matching PutAzureVNetMetadata.
//
//cloudemu:operation arm
func (m *Mock) PutAzureNSGMetadata(_ context.Context, id string, meta driver.AzureNSGMetadata) error {
	if err := driver.ValidateAzureNSGRules(meta.SecurityRules); err != nil {
		return err
	}

	if existing, ok := m.azureNSGMeta.Get(id); ok && existing.ResourceGUID != "" {
		meta.ResourceGUID = existing.ResourceGUID
	} else {
		meta.ResourceGUID = generateGUID()
	}

	m.azureNSGMeta.Set(id, cloneNSGMeta(meta))

	return nil
}

// GetAzureNSGMetadata returns the stored Azure security-group metadata for id.
func (m *Mock) GetAzureNSGMetadata(_ context.Context, id string) (driver.AzureNSGMetadata, bool) {
	meta, ok := m.azureNSGMeta.Get(id)
	if !ok {
		return driver.AzureNSGMetadata{}, false
	}

	return cloneNSGMeta(meta), true
}

// DeleteAzureNSGMetadata drops the stored metadata for id (called when the
// security group is deleted).
func (m *Mock) DeleteAzureNSGMetadata(_ context.Context, id string) {
	m.azureNSGMeta.Delete(id)
}

// UpsertAzureNSGRule creates or replaces a single custom security rule by
// name via an atomic read-modify-write on the stored metadata, leaving every
// sibling rule untouched. This is the SecurityRules sub-resource CRUD's mutation.
//
//cloudemu:operation arm
//nolint:gocritic,dupl // hugeParam: fixed interface sig; dupl: parallels UpsertAzureRoute's COW clone-one-subresource shape by design.
func (m *Mock) UpsertAzureNSGRule(_ context.Context, id string, rule driver.AzureNSGRule) (driver.AzureNSGMetadata, error) {
	var (
		updated driver.AzureNSGMetadata
		verr    error
	)

	ok := m.azureNSGMeta.Update(id, func(meta driver.AzureNSGMetadata) driver.AzureNSGMetadata {
		if verr = driver.ValidateAzureNSGRule(&rule, meta.SecurityRules); verr != nil {
			return meta
		}

		rules := append([]driver.AzureNSGRule(nil), meta.SecurityRules...)

		replaced := false

		for i := range rules {
			if rules[i].Name == rule.Name {
				rules[i] = rule
				replaced = true

				break
			}
		}

		if !replaced {
			rules = append(rules, rule)
		}

		meta.SecurityRules = rules
		updated = cloneNSGMeta(meta)

		return meta
	})
	if !ok {
		return driver.AzureNSGMetadata{}, cerrors.Newf(cerrors.NotFound, "network security group %q not found", id)
	}

	if verr != nil {
		return driver.AzureNSGMetadata{}, verr
	}

	return updated, nil
}

// DeleteAzureNSGRule removes a single custom security rule by name via an
// atomic read-modify-write, leaving every sibling rule untouched.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureNSGRule(ctx context.Context, id, ruleName string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, containers.ChildID(m.nsgID(ctx, id), "securityRules", ruleName))

	return deleteChild(m.azureNSGMeta, id, "network security group", "security rule", ruleName,
		func(meta *driver.AzureNSGMetadata) *[]driver.AzureNSGRule { return &meta.SecurityRules },
		func(v *driver.AzureNSGRule) bool { return v.Name == ruleName })
}

// PutAzureRouteTableMetadata stores the Azure-only route-table fields (region,
// routes and user tags) for the route table with the given driver id, replacing
// any previously stored metadata. An invalid route is refused, and nothing is
// stored.
//
//cloudemu:operation arm
func (m *Mock) PutAzureRouteTableMetadata(_ context.Context, id string, meta driver.AzureRouteTableMetadata) error {
	for i := range meta.Routes {
		if err := meta.Routes[i].Validate(); err != nil {
			return err
		}
	}

	m.azureRouteTableMeta.Set(id, cloneRouteTableMeta(meta))

	return nil
}

// GetAzureRouteTableMetadata returns the stored Azure route-table metadata for id.
func (m *Mock) GetAzureRouteTableMetadata(_ context.Context, id string) (driver.AzureRouteTableMetadata, bool) {
	meta, ok := m.azureRouteTableMeta.Get(id)
	if !ok {
		return driver.AzureRouteTableMetadata{}, false
	}

	return cloneRouteTableMeta(meta), true
}

// DeleteAzureRouteTableMetadata drops the stored metadata for id (called when
// the route table is deleted).
func (m *Mock) DeleteAzureRouteTableMetadata(_ context.Context, id string) {
	m.azureRouteTableMeta.Delete(id)
}

// UpsertAzureRoute creates or replaces a single route by name via an atomic
// read-modify-write on the stored route-table metadata, leaving every sibling
// route (and the table's other fields) untouched. This is the routes sub-resource
// CRUD's mutation.
//
//cloudemu:operation arm
//nolint:dupl // parallels UpsertAzureNSGRule: the same COW clone-and-mutate-one-subresource shape over a distinct metadata type by design.
func (m *Mock) UpsertAzureRoute(_ context.Context, id string, route driver.AzureRoute) (driver.AzureRouteTableMetadata, error) {
	if err := route.Validate(); err != nil {
		return driver.AzureRouteTableMetadata{}, err
	}

	var updated driver.AzureRouteTableMetadata

	ok := m.azureRouteTableMeta.Update(id, func(meta driver.AzureRouteTableMetadata) driver.AzureRouteTableMetadata {
		routes := append([]driver.AzureRoute(nil), meta.Routes...)

		replaced := false

		for i := range routes {
			if routes[i].Name == route.Name {
				routes[i] = route
				replaced = true

				break
			}
		}

		if !replaced {
			routes = append(routes, route)
		}

		meta.Routes = routes
		updated = cloneRouteTableMeta(meta)

		return meta
	})
	if !ok {
		return driver.AzureRouteTableMetadata{}, cerrors.Newf(cerrors.NotFound, "route table %q not found", id)
	}

	return updated, nil
}

// DeleteAzureRoute removes a single route by name via an atomic
// read-modify-write, leaving every sibling route untouched.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureRoute(ctx context.Context, id, routeName string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, containers.ChildID(m.routeTableID(ctx, id), "routes", routeName))

	return deleteChild(m.azureRouteTableMeta, id, "route table", "route", routeName,
		func(meta *driver.AzureRouteTableMetadata) *[]driver.AzureRoute { return &meta.Routes },
		func(v *driver.AzureRoute) bool { return v.Name == routeName })
}

// deleteChild removes the child name from the list children returns of the
// parent id, in one step. It is NotFound when either does not exist.
func deleteChild[P, C any](
	store *memstore.Store[P], id, parentKind, childKind, name string, children func(*P) *[]C, named func(*C) bool,
) error {
	missing := false

	ok := store.Update(id, func(parent P) P {
		list := children(&parent)
		*list, missing = withoutNamed(*list, named)

		return parent
	})
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", parentKind, id)
	}

	if missing {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", childKind, name)
	}

	return nil
}

// cloneRouteTableMeta deep-copies the route slice and tag map so stored and
// returned values never alias a caller's slice/map.
func cloneRouteTableMeta(meta driver.AzureRouteTableMetadata) driver.AzureRouteTableMetadata {
	out := driver.AzureRouteTableMetadata{Location: cmp.Or(meta.Location, defaultLocation)}
	if len(meta.Routes) > 0 {
		out.Routes = append([]driver.AzureRoute(nil), meta.Routes...)
	}

	if len(meta.Tags) > 0 {
		out.Tags = copyTags(meta.Tags)
	}

	if meta.DisableBgpRoutePropagation != nil {
		v := *meta.DisableBgpRoutePropagation
		out.DisableBgpRoutePropagation = &v
	}

	return out
}

// cloneVNetMeta deep-copies the address-prefix slice so stored and returned
// values never alias a caller's slice.
func cloneVNetMeta(meta driver.AzureVNetMetadata) driver.AzureVNetMetadata {
	out := driver.AzureVNetMetadata{Location: cmp.Or(meta.Location, defaultLocation), ResourceGUID: meta.ResourceGUID}
	if len(meta.AddressPrefixes) > 0 {
		out.AddressPrefixes = append([]string(nil), meta.AddressPrefixes...)
	}

	return out
}

// cloneNSGMeta deep-copies the rule slice, and each rule's application-security-group
// reference slices, so stored and returned values never alias a caller's slice.
func cloneNSGMeta(meta driver.AzureNSGMetadata) driver.AzureNSGMetadata {
	out := driver.AzureNSGMetadata{Location: cmp.Or(meta.Location, defaultLocation), ResourceGUID: meta.ResourceGUID}

	if len(meta.SecurityRules) > 0 {
		rules := append([]driver.AzureNSGRule(nil), meta.SecurityRules...)
		for i := range rules {
			rules[i].SourceASGs = append([]string(nil), rules[i].SourceASGs...)
			rules[i].DestinationASGs = append([]string(nil), rules[i].DestinationASGs...)
			rules[i].SourceAddressPrefixes = append([]string(nil), rules[i].SourceAddressPrefixes...)
			rules[i].DestinationAddressPrefixes = append([]string(nil), rules[i].DestinationAddressPrefixes...)
			rules[i].SourcePortRanges = append([]string(nil), rules[i].SourcePortRanges...)
			rules[i].DestinationPortRanges = append([]string(nil), rules[i].DestinationPortRanges...)
		}

		out.SecurityRules = rules
	}

	return out
}

// withoutNamed returns a copy of items without the first one is accepts, and
// whether there was none.
func withoutNamed[T any](items []T, is func(*T) bool) (rest []T, missing bool) {
	for i := range items {
		if is(&items[i]) {
			return append(append([]T(nil), items[:i]...), items[i+1:]...), false
		}
	}

	return items, true
}
