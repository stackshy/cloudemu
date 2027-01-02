package search

import (
	"context"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
)

// svcChildID builds the ARM ID for a resource nested under a search service.
func (m *Mock) svcChildID(resourceGroup, service, childPath string) string {
	if s, ok := m.services.Get(key(resourceGroup, service)); ok {
		return s.ID + "/" + childPath
	}

	return ""
}

// --- Admin & query keys ---

// currentAdminKeys returns the persisted admin keys, or the deterministic
// defaults when the service has never had a key regenerated.
func (m *Mock) currentAdminKeys(resourceGroup, name string) *driver.AdminKeys {
	if k, ok := m.adminKeys.Get(key(resourceGroup, name)); ok {
		out := *k

		return &out
	}

	return &driver.AdminKeys{
		Primary:   hashHex(resourceGroup, name, "admin-primary"),
		Secondary: hashHex(resourceGroup, name, "admin-secondary"),
	}
}

func (m *Mock) ListAdminKeys(ctx context.Context, resourceGroup, name string) (*driver.AdminKeys, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	return m.currentAdminKeys(resourceGroup, name), nil
}

func (m *Mock) RegenerateAdminKey(ctx context.Context, resourceGroup, name, which string) (*driver.AdminKeys, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	var isSecondary bool

	switch strings.ToLower(which) {
	case "primary":
		isSecondary = false
	case "secondary":
		isSecondary = true
	default:
		return nil, errors.Newf(errors.InvalidArgument, "invalid admin key kind %q: must be primary or secondary", which)
	}

	keys := m.currentAdminKeys(resourceGroup, name)

	// Salt with a monotonic counter so each regeneration yields a distinct key
	// and the rotation is observable via a subsequent ListAdminKeys.
	salt := "regen-" + strconv.FormatInt(m.seq.Add(1), 16)
	if isSecondary {
		keys.Secondary = hashHex(resourceGroup, name, "admin-secondary", salt)
	} else {
		keys.Primary = hashHex(resourceGroup, name, "admin-primary", salt)
	}

	m.adminKeys.Set(key(resourceGroup, name), keys)

	out := *keys

	return &out, nil
}

func (m *Mock) ListQueryKeys(ctx context.Context, resourceGroup, name string) ([]driver.QueryKey, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	prefix := key(resourceGroup, name) + "/"
	out := []driver.QueryKey{{Name: "", Key: hashHex(resourceGroup, name, "query-default")}}

	for k, qk := range m.queryKeys.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *qk)
		}
	}

	return out, nil
}

func (m *Mock) CreateQueryKey(ctx context.Context, resourceGroup, name, keyName string) (*driver.QueryKey, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	qk := &driver.QueryKey{Name: keyName, Key: hashHex(resourceGroup, name, "query", keyName)}
	m.queryKeys.Set(key(resourceGroup, name, qk.Key), qk)

	out := *qk

	return &out, nil
}

func (m *Mock) DeleteQueryKey(ctx context.Context, resourceGroup, name, queryKey string) error {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return err
	}

	if !m.queryKeys.Delete(key(resourceGroup, name, queryKey)) {
		return errors.Newf(errors.NotFound, "query key not found")
	}

	return nil
}

// --- Shared private links ---

func (m *Mock) PutSharedPrivateLink(
	ctx context.Context, resourceGroup, name, linkName, groupID, privateLinkID string,
) (*driver.SharedPrivateLink, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	l := &driver.SharedPrivateLink{
		ID:                m.svcChildID(resourceGroup, name, "sharedPrivateLinkResources/"+linkName),
		Name:              linkName,
		GroupID:           groupID,
		PrivateLinkID:     privateLinkID,
		Status:            "Pending",
		ProvisioningState: driver.StateSucceeded,
	}
	m.sharedLinks.Set(key(resourceGroup, name, "spl", linkName), l)

	out := *l

	return &out, nil
}

func (m *Mock) GetSharedPrivateLink(ctx context.Context, resourceGroup, name, linkName string) (*driver.SharedPrivateLink, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	l, ok := m.sharedLinks.Get(key(resourceGroup, name, "spl", linkName))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "shared private link %q not found", linkName)
	}

	out := *l

	return &out, nil
}

func (m *Mock) DeleteSharedPrivateLink(ctx context.Context, resourceGroup, name, linkName string) (err error) {
	sub := m.serviceSub(ctx, resourceGroup, name)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Search/searchServices/sharedPrivateLinkResources",
		name, linkName)

	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return err
	}

	m.sharedLinks.Delete(key(resourceGroup, name, "spl", linkName))

	return nil
}

func (m *Mock) ListSharedPrivateLinks(ctx context.Context, resourceGroup, name string) ([]driver.SharedPrivateLink, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	prefix := key(resourceGroup, name, "spl") + "/"
	out := make([]driver.SharedPrivateLink, 0)

	for k, l := range m.sharedLinks.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *l)
		}
	}

	return out, nil
}

// --- Private endpoint connections ---

func (m *Mock) PutPrivateEndpointConnection(
	ctx context.Context, resourceGroup, name, connName, status string,
) (*driver.PrivateEndpointConnection, error) {
	return m.UpsertPrivateEndpointConnection(ctx, resourceGroup, name, connName, driver.PrivateEndpointConnectionConfig{
		Status: status,
	})
}

func (m *Mock) UpsertPrivateEndpointConnection(
	ctx context.Context, resourceGroup, name, connName string, cfg driver.PrivateEndpointConnectionConfig,
) (*driver.PrivateEndpointConnection, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	status := cfg.Status
	if status == "" {
		status = "Approved"
	}

	c := &driver.PrivateEndpointConnection{
		ID:                m.svcChildID(resourceGroup, name, "privateEndpointConnections/"+connName),
		Name:              connName,
		Status:            status,
		Description:       cfg.Description,
		ProvisioningState: driver.StateSucceeded,
	}
	m.privateConns.Set(key(resourceGroup, name, "pec", connName), c)

	out := *c

	return &out, nil
}

func (m *Mock) GetPrivateEndpointConnection(
	ctx context.Context, resourceGroup, name, connName string,
) (*driver.PrivateEndpointConnection, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	c, ok := m.privateConns.Get(key(resourceGroup, name, "pec", connName))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "private endpoint connection %q not found", connName)
	}

	out := *c

	return &out, nil
}

func (m *Mock) DeletePrivateEndpointConnection(ctx context.Context, resourceGroup, name, connName string) (err error) {
	sub := m.serviceSub(ctx, resourceGroup, name)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Search/searchServices/privateEndpointConnections",
		name, connName)

	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return err
	}

	if !m.privateConns.Delete(key(resourceGroup, name, "pec", connName)) {
		return errors.Newf(errors.NotFound, "private endpoint connection %q not found", connName)
	}

	return nil
}

func (m *Mock) ListPrivateEndpointConnections(
	ctx context.Context, resourceGroup, name string,
) ([]driver.PrivateEndpointConnection, error) {
	if err := m.requireService(ctx, resourceGroup, name); err != nil {
		return nil, err
	}

	prefix := key(resourceGroup, name, "pec") + "/"
	out := make([]driver.PrivateEndpointConnection, 0)

	for k, c := range m.privateConns.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *c)
		}
	}

	return out, nil
}
