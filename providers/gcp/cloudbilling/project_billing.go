package cloudbilling

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

func billingInfoName(project string) string { return "projects/" + project + "/billingInfo" }

// GetProjectBillingInfo returns the billing link of project. A project with no
// link yet reports a well-formed, billing-disabled record, as real GCP does.
func (m *Mock) GetProjectBillingInfo(_ context.Context, project string) (*driver.ProjectBillingInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if pi, ok := m.projectInfo[project]; ok {
		cp := *pi
		return &cp, nil
	}

	return &driver.ProjectBillingInfo{Name: billingInfoName(project), ProjectID: project}, nil
}

// UpdateProjectBillingInfo links project to accountName, or unlinks it when
// accountName is empty. billingEnabled follows the target account being open.
func (m *Mock) UpdateProjectBillingInfo(_ context.Context, project, accountName string) (*driver.ProjectBillingInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	enabled := false

	if accountName != "" {
		acct, ok := m.accounts[strings.TrimPrefix(accountName, driver.AccountsPrefix)]
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "billing account not found: %s", accountName)
		}

		enabled = acct.Open
	}

	pi := &driver.ProjectBillingInfo{
		Name:               billingInfoName(project),
		ProjectID:          project,
		BillingAccountName: accountName,
		BillingEnabled:     enabled,
	}
	m.projectInfo[project] = pi
	cp := *pi

	return &cp, nil
}

// ListProjectBillingInfo returns the projects linked to account id, sorted by
// project.
func (m *Mock) ListProjectBillingInfo(_ context.Context, id string) ([]driver.ProjectBillingInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.accounts[id]; !ok {
		return nil, accountNotFound(id)
	}

	name := driver.AccountsPrefix + id

	var linked []driver.ProjectBillingInfo

	for _, p := range slices.Sorted(maps.Keys(m.projectInfo)) {
		if pi := m.projectInfo[p]; pi.BillingAccountName == name {
			linked = append(linked, *pi)
		}
	}

	return linked, nil
}
