package ai

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azureai/driver"
)

const (
	csConnectionsColl = "connections"
	defaultAuthType   = "None"
)

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}

	b, err := json.Marshal(in)
	if err != nil {
		return nil
	}

	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}

	return out
}

func cloneAccountConnection(c *driver.AccountConnection) *driver.AccountConnection {
	out := *c
	out.IsSharedToAll = cloneBoolPtr(c.IsSharedToAll)
	out.UseWorkspaceManagedIdentity = cloneBoolPtr(c.UseWorkspaceManagedIdentity)
	out.Metadata = copyMap(c.Metadata)
	out.SharedUserList = slices.Clone(c.SharedUserList)
	out.Credentials = cloneAnyMap(c.Credentials)

	return &out
}

func projectConnectionKey(resourceGroup, account, project, name string) string {
	return key(resourceGroup, account, "projects", project, csConnectionsColl, name)
}

func projectConnectionPrefix(resourceGroup, account, project string) string {
	return key(resourceGroup, account, "projects", project, csConnectionsColl) + "/"
}

func (m *Mock) requireProject(resourceGroup, account, project string) error {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return err
	}

	if !m.projects.Has(childKey(resourceGroup, account, "projects", project)) {
		return errors.Newf(errors.NotFound, "project %q not found", project)
	}

	return nil
}

func newConnectionFromConfig(id string, cfg *driver.AccountConnectionConfig, createdAt string) *driver.AccountConnection {
	authType := cfg.AuthType
	if authType == "" {
		authType = defaultAuthType
	}

	return &driver.AccountConnection{
		ID:                          id,
		Name:                        cfg.Name,
		AuthType:                    authType,
		Category:                    cfg.Category,
		Target:                      cfg.Target,
		Error:                       cfg.Error,
		ExpiryTime:                  cfg.ExpiryTime,
		IsSharedToAll:               cloneBoolPtr(cfg.IsSharedToAll),
		Metadata:                    copyMap(cfg.Metadata),
		PeRequirement:               cfg.PeRequirement,
		PeStatus:                    cfg.PeStatus,
		SharedUserList:              slices.Clone(cfg.SharedUserList),
		UseWorkspaceManagedIdentity: cloneBoolPtr(cfg.UseWorkspaceManagedIdentity),
		Credentials:                 cloneAnyMap(cfg.Credentials),
		CreatedAt:                   createdAt,
	}
}

func applyConnectionUpdate(dst *driver.AccountConnection, upd *driver.AccountConnectionUpdate) {
	applyConnectionStringUpdates(dst, upd)
	applyConnectionExtraUpdates(dst, upd)
}

func applyConnectionStringUpdates(dst *driver.AccountConnection, upd *driver.AccountConnectionUpdate) {
	if upd.AuthType != nil && *upd.AuthType != "" {
		dst.AuthType = *upd.AuthType
	}

	if upd.Category != nil {
		dst.Category = *upd.Category
	}

	if upd.Target != nil {
		dst.Target = *upd.Target
	}

	if upd.Error != nil {
		dst.Error = *upd.Error
	}

	if upd.ExpiryTime != nil {
		dst.ExpiryTime = *upd.ExpiryTime
	}

	if upd.PeRequirement != nil {
		dst.PeRequirement = *upd.PeRequirement
	}

	if upd.PeStatus != nil {
		dst.PeStatus = *upd.PeStatus
	}
}

func applyConnectionExtraUpdates(dst *driver.AccountConnection, upd *driver.AccountConnectionUpdate) {
	if upd.IsSharedToAll != nil {
		dst.IsSharedToAll = cloneBoolPtr(upd.IsSharedToAll)
	}

	if upd.Metadata != nil {
		dst.Metadata = copyMap(*upd.Metadata)
	}

	if upd.SharedUserList != nil {
		dst.SharedUserList = slices.Clone(*upd.SharedUserList)
	}

	if upd.UseWorkspaceManagedIdentity != nil {
		dst.UseWorkspaceManagedIdentity = cloneBoolPtr(upd.UseWorkspaceManagedIdentity)
	}

	if upd.Credentials != nil {
		dst.Credentials = cloneAnyMap(*upd.Credentials)
	}
}

func connectionMatchesFilter(c *driver.AccountConnection, f driver.ConnectionListFilter) bool {
	if f.Category != "" && !strings.EqualFold(c.Category, f.Category) {
		return false
	}

	if f.Target != "" && !strings.EqualFold(c.Target, f.Target) {
		return false
	}

	return true
}

// CreateAccountConnection creates or replaces a connection under an account.
//
//nolint:gocritic // cfg matches the driver signature; copied once on entry.
func (m *Mock) CreateAccountConnection(_ context.Context, cfg driver.AccountConnectionConfig) (*driver.AccountConnection, error) {
	if err := m.requireAccount(cfg.ResourceGroup, cfg.Account); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "connection name is required")
	}

	id := m.subResourceID(cfg.ResourceGroup, cfg.Account, csConnectionsColl, cfg.Name)
	conn := newConnectionFromConfig(id, &cfg, m.now())
	m.accountConnections.Set(childKey(cfg.ResourceGroup, cfg.Account, csConnectionsColl, cfg.Name), conn)

	return cloneAccountConnection(conn), nil
}

// GetAccountConnection fetches an account-level connection by name.
func (m *Mock) GetAccountConnection(
	_ context.Context, resourceGroup, account, name string,
) (*driver.AccountConnection, error) {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return nil, err
	}

	c, ok := m.accountConnections.Get(childKey(resourceGroup, account, csConnectionsColl, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "connection %q not found", name)
	}

	return cloneAccountConnection(c), nil
}

// UpdateAccountConnection applies a partial update to an account-level connection.
//
//nolint:gocritic // upd matches the driver signature; copied once on entry.
func (m *Mock) UpdateAccountConnection(
	_ context.Context, resourceGroup, account, name string, upd driver.AccountConnectionUpdate,
) (*driver.AccountConnection, error) {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return nil, err
	}

	k := childKey(resourceGroup, account, csConnectionsColl, name)

	var result *driver.AccountConnection

	if !m.accountConnections.Update(k, func(c *driver.AccountConnection) *driver.AccountConnection {
		updated := cloneAccountConnection(c)
		applyConnectionUpdate(updated, &upd)
		result = cloneAccountConnection(updated)

		return updated
	}) {
		return nil, errors.Newf(errors.NotFound, "connection %q not found", name)
	}

	return result, nil
}

// DeleteAccountConnection deletes an account-level connection.
func (m *Mock) DeleteAccountConnection(ctx context.Context, resourceGroup, account, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", resourceGroup,
		"Microsoft.CognitiveServices/accounts/connections", account, name)

	if err := m.requireAccount(resourceGroup, account); err != nil {
		return err
	}

	if !m.accountConnections.Delete(childKey(resourceGroup, account, csConnectionsColl, name)) {
		return errors.Newf(errors.NotFound, "connection %q not found", name)
	}

	return nil
}

// ListAccountConnections lists account-level connections matching filter, sorted by name.
func (m *Mock) ListAccountConnections(
	_ context.Context, resourceGroup, account string, filter driver.ConnectionListFilter,
) ([]driver.AccountConnection, error) {
	if err := m.requireAccount(resourceGroup, account); err != nil {
		return nil, err
	}

	prefix := childPrefix(resourceGroup, account, csConnectionsColl)
	out := make([]driver.AccountConnection, 0)

	for k, c := range m.accountConnections.All() {
		if strings.HasPrefix(k, prefix) && connectionMatchesFilter(c, filter) {
			out = append(out, *cloneAccountConnection(c))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// CreateProjectConnection creates or replaces a connection under an AI Foundry project.
//
//nolint:gocritic // cfg matches the driver signature; copied once on entry.
func (m *Mock) CreateProjectConnection(_ context.Context, cfg driver.AccountConnectionConfig) (*driver.AccountConnection, error) {
	if err := m.requireProject(cfg.ResourceGroup, cfg.Account, cfg.Project); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "connection name is required")
	}

	id := m.subResourceID(cfg.ResourceGroup, cfg.Account, "projects", cfg.Project) + "/" + csConnectionsColl + "/" + cfg.Name
	conn := newConnectionFromConfig(id, &cfg, m.now())
	m.projectConnections.Set(projectConnectionKey(cfg.ResourceGroup, cfg.Account, cfg.Project, cfg.Name), conn)

	return cloneAccountConnection(conn), nil
}

// GetProjectConnection fetches a project-level connection by name.
func (m *Mock) GetProjectConnection(
	_ context.Context, resourceGroup, account, project, name string,
) (*driver.AccountConnection, error) {
	if err := m.requireProject(resourceGroup, account, project); err != nil {
		return nil, err
	}

	c, ok := m.projectConnections.Get(projectConnectionKey(resourceGroup, account, project, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "project connection %q not found", name)
	}

	return cloneAccountConnection(c), nil
}

// UpdateProjectConnection applies a partial update to a project-level connection.
//
//nolint:gocritic // upd matches the driver signature; copied once on entry.
func (m *Mock) UpdateProjectConnection(
	_ context.Context, resourceGroup, account, project, name string, upd driver.AccountConnectionUpdate,
) (*driver.AccountConnection, error) {
	if err := m.requireProject(resourceGroup, account, project); err != nil {
		return nil, err
	}

	k := projectConnectionKey(resourceGroup, account, project, name)

	var result *driver.AccountConnection

	if !m.projectConnections.Update(k, func(c *driver.AccountConnection) *driver.AccountConnection {
		updated := cloneAccountConnection(c)
		applyConnectionUpdate(updated, &upd)
		result = cloneAccountConnection(updated)

		return updated
	}) {
		return nil, errors.Newf(errors.NotFound, "project connection %q not found", name)
	}

	return result, nil
}

// DeleteProjectConnection deletes a project-level connection.
func (m *Mock) DeleteProjectConnection(ctx context.Context, resourceGroup, account, project, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, "", resourceGroup,
		"Microsoft.CognitiveServices/accounts/projects/connections", account, project, name)

	if err := m.requireProject(resourceGroup, account, project); err != nil {
		return err
	}

	if !m.projectConnections.Delete(projectConnectionKey(resourceGroup, account, project, name)) {
		return errors.Newf(errors.NotFound, "project connection %q not found", name)
	}

	return nil
}

// ListProjectConnections lists project-level connections matching filter. When
// filter.IncludeAll is true, shared account-level connections are included.
func (m *Mock) ListProjectConnections(
	_ context.Context, resourceGroup, account, project string, filter driver.ConnectionListFilter,
) ([]driver.AccountConnection, error) {
	if err := m.requireProject(resourceGroup, account, project); err != nil {
		return nil, err
	}

	prefix := projectConnectionPrefix(resourceGroup, account, project)
	out := make([]driver.AccountConnection, 0)
	seen := make(map[string]bool)

	for k, c := range m.projectConnections.All() {
		if strings.HasPrefix(k, prefix) && connectionMatchesFilter(c, filter) {
			out = append(out, *cloneAccountConnection(c))
			seen[strings.ToLower(c.Name)] = true
		}
	}

	if filter.IncludeAll {
		out = m.appendSharedAccountConnections(resourceGroup, account, filter, seen, out)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

func (m *Mock) appendSharedAccountConnections(
	resourceGroup, account string, filter driver.ConnectionListFilter,
	seen map[string]bool, out []driver.AccountConnection,
) []driver.AccountConnection {
	acctPrefix := childPrefix(resourceGroup, account, csConnectionsColl)

	for k, c := range m.accountConnections.All() {
		if !strings.HasPrefix(k, acctPrefix) || c.IsSharedToAll == nil || !*c.IsSharedToAll {
			continue
		}

		if seen[strings.ToLower(c.Name)] || !connectionMatchesFilter(c, filter) {
			continue
		}

		out = append(out, *cloneAccountConnection(c))
	}

	return out
}
