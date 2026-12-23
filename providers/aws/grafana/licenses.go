package grafana

import (
	"context"
	"errors"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

func validateLicenseType(licenseType string) error {
	return validateEnum("licenseType", licenseType, driver.LicenseEnterprise, driver.LicenseEnterpriseFreeTrial)
}

// AssociateLicense gives a workspace a Grafana Enterprise license. AWS no longer
// supports the free trial, so only a full license can be associated. A license
// bought through the service has no expiration.
func (m *Mock) AssociateLicense(_ context.Context, in *driver.AssociateLicenseInput) (*driver.Workspace, error) {
	if err := validateLicenseType(in.LicenseType); err != nil {
		return nil, err
	}

	if in.LicenseType == driver.LicenseEnterpriseFreeTrial {
		return nil, validation("licenseType", "Grafana Enterprise free trials are no longer supported")
	}

	if err := validateLength("grafanaToken", in.GrafanaToken, 0, maxGrafanaTokenLen); err != nil {
		return nil, err
	}

	return m.changeLicense(in.WorkspaceID, driver.StatusUpgrading, func(w *driver.Workspace) error {
		w.LicenseType = in.LicenseType
		if in.GrafanaToken != "" {
			w.GrafanaToken = in.GrafanaToken
		}

		return nil
	})
}

// DisassociateLicense removes the Enterprise license from a workspace.
func (m *Mock) DisassociateLicense(_ context.Context, workspaceID, licenseType string) (*driver.Workspace, error) {
	if err := validateLicenseType(licenseType); err != nil {
		return nil, err
	}

	return m.changeLicense(workspaceID, driver.StatusUpdating, func(w *driver.Workspace) error {
		if w.LicenseType != licenseType {
			return validation("licenseType", "workspace %s does not have an %s license", w.ID, licenseType)
		}

		w.LicenseType = ""
		w.GrafanaToken = ""

		return nil
	})
}

// changeLicense is changeWorkspace for the license operations, which do not
// declare a ConflictException: a workspace that is not active is a
// ValidationException there.
func (m *Mock) changeLicense(id, status string, change func(*driver.Workspace) error) (*driver.Workspace, error) {
	w, err := m.changeWorkspace(id, status, change)

	return w, withoutConflict(err)
}

// withoutConflict turns a ConflictException into a ValidationException, for the
// operations that do not declare the first. It returns other errors as they are.
func withoutConflict(err error) error {
	var apiErr *driver.APIError
	if errors.As(err, &apiErr) && apiErr.Exception == driver.ExConflict {
		return validation("workspaceId", "%s", cerrors.Message(err))
	}

	return err
}
