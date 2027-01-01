package postgresflex

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var _ rdsdriver.ServerAdministrators = (*Mock)(nil)

// SetServerAdministrator adds a Microsoft Entra administrator, or replaces the
// one with the same object id.
//
//cloudemu:operation arm
//nolint:gocritic // cfg matches the ServerAdministrators capability interface signature.
func (m *Mock) SetServerAdministrator(
	_ context.Context, cfg rdsdriver.ServerAdministratorConfig,
) (*rdsdriver.ServerAdministrator, error) {
	if cfg.ObjectID == "" || cfg.PrincipalName == "" {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue,
			"objectId and principalName are required")
	}

	if cfg.PrincipalType != "" && !slices.Contains([]string{"Unknown", "User", "Group", "ServicePrincipal"}, cfg.PrincipalType) {
		return nil, cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue,
			"principalType "+cfg.PrincipalType+" is invalid: it must be User, Group or ServicePrincipal")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	admin := rdsdriver.ServerAdministrator{
		Server: cfg.Server, ObjectID: cfg.ObjectID, PrincipalName: cfg.PrincipalName,
		PrincipalType: cfg.PrincipalType, TenantID: cfg.TenantID,
		ARN: m.childARN(cfg.Server, "administrators", cfg.ObjectID),
	}

	m.administrators.Set(administratorKey(cfg.Server, cfg.ObjectID), admin)

	return &admin, nil
}

// administratorKey ignores the case of the object id, a GUID.
func administratorKey(server, objectID string) string {
	return childKey(server, strings.ToLower(objectID))
}

// GetServerAdministrator returns one administrator.
func (m *Mock) GetServerAdministrator(
	_ context.Context, server, objectID string,
) (*rdsdriver.ServerAdministrator, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	admin, ok := m.administrators.Get(administratorKey(server, objectID))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "administrator %q not found on server %q", objectID, server)
	}

	return &admin, nil
}

// ListServerAdministrators returns the administrators of a server.
func (m *Mock) ListServerAdministrators(_ context.Context, server string) ([]rdsdriver.ServerAdministrator, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []rdsdriver.ServerAdministrator{}

	for _, admin := range m.administrators.SortedValues() {
		if admin.Server == server {
			out = append(out, admin)
		}
	}

	return out, nil
}

// DeleteServerAdministrator removes one administrator.
//
//cloudemu:operation arm
func (m *Mock) DeleteServerAdministrator(_ context.Context, server, objectID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.administrators.Delete(administratorKey(server, objectID)) {
		return cerrors.Newf(cerrors.NotFound, "administrator %q not found on server %q", objectID, server)
	}

	return nil
}
