package grafana

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// CreateWorkspace provisions a new workspace with
// stable computed fields (id, arn, endpoint, grafanaVersion, created). The
// nested vpcConfiguration and networkAccessControl blocks are carried verbatim
// so a DescribeWorkspace reflects exactly what the caller sent.
func (m *Mock) CreateWorkspace(_ context.Context, in *driver.CreateWorkspaceInput) (*driver.Workspace, error) {
	if err := validateCreate(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.purgeDeleted()

	id := newID()
	now := m.now()

	ws := driver.Workspace{
		ID:                       id,
		Arn:                      m.workspaceARN(id),
		Name:                     in.Name,
		Description:              in.Description,
		Status:                   driver.StatusActive,
		Endpoint:                 m.workspaceEndpoint(id),
		GrafanaVersion:           firstNonEmpty(in.GrafanaVersion, defaultGrafanaVersion),
		Created:                  now,
		Modified:                 now,
		AccountAccessType:        in.AccountAccessType,
		PermissionType:           in.PermissionType,
		AuthenticationProviders:  copyStrings(in.AuthenticationProviders),
		SamlConfigurationStatus:  driver.SamlNotConfigured,
		DataSources:              copyStrings(in.DataSources),
		NotificationDestinations: copyStrings(in.NotificationDestinations),
		OrganizationalUnits:      copyStrings(in.OrganizationalUnits),
		OrganizationRoleName:     in.OrganizationRoleName,
		WorkspaceRoleArn:         in.RoleArn,
		StackSetName:             in.StackSetName,
		Configuration:            firstNonEmpty(in.Configuration, defaultConfiguration),
		VpcConfiguration:         copyRaw(in.VpcConfiguration),
		NetworkAccessControl:     copyRaw(in.NetworkAccessControl),
		Tags:                     copyTags(in.Tags),
	}

	m.workspaces.Set(id, ws)
	m.beginStatus(id, driver.StatusCreating)

	return m.describe(id)
}

func validateCreate(in *driver.CreateWorkspaceInput) error {
	if err := validateAccessTypes(&in.AccountAccessType, &in.PermissionType); err != nil {
		return err
	}

	if err := validateAuthProviders(in.AuthenticationProviders); err != nil {
		return err
	}

	// The input cannot tell an empty name from an absent one, which is allowed.
	var name *string
	if in.Name != "" {
		name = &in.Name
	}

	if err := validateNaming(name, &in.Description); err != nil {
		return err
	}

	if err := validateTags(in.Tags); err != nil {
		return err
	}

	if in.GrafanaVersion != "" && !slices.Contains(supportedVersions(), in.GrafanaVersion) {
		return validation("grafanaVersion", "Grafana version %q is not supported", in.GrafanaVersion)
	}

	if in.Configuration == "" {
		return nil
	}

	return validateConfiguration(in.Configuration)
}

// validateAccessTypes checks the two enums that create and update share. A nil
// value was omitted from an update.
func validateAccessTypes(accountAccess, permission *string) error {
	if err := validateOptionalEnum("accountAccessType", accountAccess,
		driver.AccessCurrentAccount, driver.AccessOrganization); err != nil {
		return err
	}

	return validateOptionalEnum("permissionType", permission,
		driver.PermissionCustomerManaged, driver.PermissionServiceManaged)
}

// DescribeWorkspace returns a copy of the workspace. The stored computed fields
// are returned unchanged so repeated reads never drift.
func (m *Mock) DescribeWorkspace(_ context.Context, id string) (*driver.Workspace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.describe(id)
}

// UpdateWorkspace merges the fields the request supplied, leaving omitted
// optional parameters unchanged. The computed id, arn, endpoint,
// grafanaVersion, status and created are preserved; modified is bumped.
func (m *Mock) UpdateWorkspace(_ context.Context, in *driver.UpdateWorkspaceInput) (*driver.Workspace, error) {
	if err := validateAccessTypes(in.AccountAccessType, in.PermissionType); err != nil {
		return nil, err
	}

	if err := validateNaming(in.Name, in.Description); err != nil {
		return nil, err
	}

	return m.changeWorkspace(in.ID, driver.StatusUpdating, func(w *driver.Workspace) error {
		applyWorkspaceUpdate(w, in)

		return nil
	})
}

// applyWorkspaceUpdate applies the present fields of an UpdateWorkspaceInput onto
// a stored workspace. A nil pointer field means the parameter was omitted and
// the stored value is left unchanged.
func applyWorkspaceUpdate(w *driver.Workspace, in *driver.UpdateWorkspaceInput) {
	setString(&w.AccountAccessType, in.AccountAccessType)
	setString(&w.PermissionType, in.PermissionType)
	setString(&w.OrganizationRoleName, in.OrganizationRoleName)
	setString(&w.StackSetName, in.StackSetName)
	setString(&w.WorkspaceRoleArn, in.RoleArn)
	setString(&w.Name, in.Name)
	setString(&w.Description, in.Description)
	setStrings(&w.DataSources, in.DataSources)
	setStrings(&w.NotificationDestinations, in.NotificationDestinations)
	setStrings(&w.OrganizationalUnits, in.OrganizationalUnits)

	switch {
	case in.RemoveVpcConfiguration:
		w.VpcConfiguration = nil
	case in.VpcConfiguration != nil:
		w.VpcConfiguration = copyRaw(in.VpcConfiguration)
	}

	switch {
	case in.RemoveNetworkAccessConfiguration:
		w.NetworkAccessControl = nil
	case in.NetworkAccessControl != nil:
		w.NetworkAccessControl = copyRaw(in.NetworkAccessControl)
	}
}

// DeleteWorkspace removes a workspace, with everything in it, and returns its
// final description with a DELETING status. With config.Options.AsyncSettle the
// workspace stays visible as DELETING until it settles; otherwise the next
// DescribeWorkspace already yields ResourceNotFoundException.
func (m *Mock) DeleteWorkspace(_ context.Context, id string) (*driver.Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	w, err := m.requireActive(id)
	if err != nil {
		return nil, err
	}

	out := copyWorkspace(w)
	out.Status = driver.StatusDeleting

	m.beginStatus(id, driver.StatusDeleting)
	m.deleting[id] = true
	m.purgeDeleted()

	return &out, nil
}

// ListWorkspaces returns a deterministic page of workspace summaries ordered by
// id.
func (m *Mock) ListWorkspaces(_ context.Context, page driver.Page) (workspaces []driver.Workspace, nextToken string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	stored := make([]driver.Workspace, 0, m.workspaces.Len())

	for _, id := range slices.Sorted(slices.Values(m.workspaces.Keys())) {
		if w, ok := m.lookup(id); ok {
			stored = append(stored, w)
		}
	}

	start, end, next := paginate(len(stored), page)

	out := make([]driver.Workspace, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, copyWorkspace(&stored[i]))
	}

	return out, next, nil
}

// setString overwrites the target with the pointed-to value when the update
// supplied it (a non-nil pointer), and leaves it unchanged otherwise.
func setString(dst, src *string) {
	if src != nil {
		*dst = *src
	}
}

// setStrings overwrites the target slice when the update supplied it.
func setStrings(dst, src *[]string) {
	if src != nil {
		*dst = copyStrings(*src)
	}
}

// firstNonEmpty returns a if it is non-empty, otherwise b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
