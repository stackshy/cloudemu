package healthcareapis

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/healthcareapis/driver"
)

// CreateOrUpdateDicom creates a new DICOM service or updates an existing one under
// its parent workspace. The parent workspace must exist: otherwise it returns a
// NotFound error (the wire layer maps it to ParentResourceNotFound). The computed
// etag, provisioningState, serviceUrl, authentication defaults and identity ids are
// minted once at create and preserved across updates. It returns the stored
// service and whether it was newly created.
func (m *Mock) CreateOrUpdateDicom(
	_ context.Context, sub, rg, workspace, name, location string, in *driver.DicomInput,
) (driver.DicomService, bool, error) {
	return createChild(m, m.dicom, sub, rg, workspace, driver.DicomType, name,
		func() driver.DicomService { return m.newDicom(sub, rg, workspace, name, location) },
		func(d *driver.DicomService) { m.applyDicomInput(d, in) },
		cloneDicom)
}

// newDicom seeds a fresh DICOM service with its immutable identity, its computed,
// stable fields and its read-only authentication configuration.
func (m *Mock) newDicom(sub, rg, workspace, name, location string) driver.DicomService {
	id := childKey(sub, rg, workspace, driver.DicomType, name)

	return driver.DicomService{
		Subscription:        sub,
		ResourceGroup:       rg,
		WorkspaceName:       workspace,
		Name:                name,
		Location:            location,
		PublicNetworkAccess: publicNetworkEnabled,
		Etag:                idgen.SyntheticGUID("etag/" + id),
		ProvisioningState:   stateSucceeded,
		ServiceURL:          serviceHost(workspace, name, dicomURLSuffix),
		Authority:           authorityHostPrefix + m.tenantID,
		Audiences:           []string{dicomDefaultAudience},
	}
}

// applyDicomInput overlays the mutable request fields onto d, leaving the immutable
// location, computed fields and read-only authentication untouched.
func (m *Mock) applyDicomInput(d *driver.DicomService, in *driver.DicomInput) {
	if in.Tags != nil {
		d.Tags = maps.Clone(in.Tags)
	}

	if in.Identity != nil {
		d.Identity = m.resolveIdentity(in.Identity, childKey(d.Subscription, d.ResourceGroup, d.WorkspaceName, driver.DicomType, d.Name))
	}

	if in.Cors != nil {
		d.Cors = cloneCors(in.Cors)
	}

	if in.PublicNetworkAccess != nil && *in.PublicNetworkAccess != "" {
		d.PublicNetworkAccess = *in.PublicNetworkAccess
	}
}

// GetDicom returns the DICOM service, or a NotFound error.
func (m *Mock) GetDicom(_ context.Context, sub, rg, workspace, name string) (driver.DicomService, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	d, ok := m.dicom.Get(childKey(sub, rg, workspace, driver.DicomType, name))
	if !ok {
		return driver.DicomService{}, cerrors.Newf(cerrors.NotFound, "healthcareapis dicom service %q not found", name)
	}

	return cloneDicom(d), nil
}

// DeleteDicom removes the DICOM service, reporting whether it existed.
func (m *Mock) DeleteDicom(ctx context.Context, sub, rg, workspace, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.HealthcareApis/workspaces/dicomservices", workspace, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.dicom.Delete(childKey(sub, rg, workspace, driver.DicomType, name)), nil
}

// ListDicomByWorkspace returns every DICOM service under the workspace, sorted by
// name.
func (m *Mock) ListDicomByWorkspace(_ context.Context, sub, rg, workspace string) ([]driver.DicomService, error) {
	prefix := workspaceKey(sub, rg, workspace) + "/" + driver.DicomType + "/"

	return listChildren(m, m.dicom, sub, rg, workspace, prefix, cloneDicom, func(d *driver.DicomService) string { return d.Name })
}

// cloneDicom deep-copies a stored DICOM service so callers never alias the backing
// store.
func cloneDicom(d *driver.DicomService) driver.DicomService {
	out := *d
	out.Tags = maps.Clone(d.Tags)
	out.Identity = cloneIdentity(d.Identity)
	out.Cors = cloneCors(d.Cors)
	out.Audiences = append([]string(nil), d.Audiences...)

	return out
}
