package healthcareapis

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/healthcareapis/driver"
)

// CreateOrUpdateFhir creates a new FHIR service or updates an existing one under
// its parent workspace. The parent workspace must exist: otherwise it returns a
// NotFound error (the wire layer maps it to ParentResourceNotFound). The computed
// etag, provisioningState, identity ids and authentication defaults are minted
// once at create and preserved across updates. It returns the stored service and
// whether it was newly created.
func (m *Mock) CreateOrUpdateFhir(
	_ context.Context, sub, rg, workspace, name, location string, in *driver.FhirInput,
) (driver.FhirService, bool, error) {
	return createChild(m, m.fhir, sub, rg, workspace, driver.FhirType, name,
		func() driver.FhirService { return m.newFhir(sub, rg, workspace, name, location) },
		func(f *driver.FhirService) { m.applyFhirInput(f, in) },
		cloneFhir)
}

// newFhir seeds a fresh FHIR service with its immutable identity, its ARM defaults
// and its computed, stable fields. The authentication defaults (authority from the
// estate tenant, audience from the deterministic service host) are minted here so
// a read echoes byte-stable values.
func (m *Mock) newFhir(sub, rg, workspace, name, location string) driver.FhirService {
	id := childKey(sub, rg, workspace, driver.FhirType, name)

	return driver.FhirService{
		Subscription:        sub,
		ResourceGroup:       rg,
		WorkspaceName:       workspace,
		Name:                name,
		Location:            location,
		Kind:                kindFhirR4,
		Authority:           authorityHostPrefix + m.tenantID,
		Audience:            serviceHost(workspace, name, fhirURLSuffix),
		PublicNetworkAccess: publicNetworkEnabled,
		Etag:                idgen.SyntheticGUID("etag/" + id),
		ProvisioningState:   stateSucceeded,
	}
}

// applyFhirInput overlays the mutable request fields onto f, leaving the immutable
// location and computed fields untouched. A nil pointer/slice means "not supplied":
// the stored (or default) value is preserved, so a PATCH merges only what it names.
func (m *Mock) applyFhirInput(f *driver.FhirService, in *driver.FhirInput) {
	if in.Tags != nil {
		f.Tags = maps.Clone(in.Tags)
	}

	if in.Kind != nil && *in.Kind != "" {
		f.Kind = *in.Kind
	}

	if in.Identity != nil {
		f.Identity = m.resolveIdentity(in.Identity, childKey(f.Subscription, f.ResourceGroup, f.WorkspaceName, driver.FhirType, f.Name))
	}

	applyFhirAuth(f, in)

	if in.Cors != nil {
		f.Cors = cloneCors(in.Cors)
	}

	if in.PublicNetworkAccess != nil && *in.PublicNetworkAccess != "" {
		f.PublicNetworkAccess = *in.PublicNetworkAccess
	}

	applyFhirAcrExport(f, in)
}

// applyFhirAcrExport overlays the export and ACR configuration blocks, each
// preserved when the request omits it.
func applyFhirAcrExport(f *driver.FhirService, in *driver.FhirInput) {
	if in.ExportStorageName != nil {
		f.ExportStorageName = *in.ExportStorageName
	}

	if in.AcrLoginServers != nil {
		f.AcrLoginServers = append([]string(nil), in.AcrLoginServers...)
	}

	if in.AcrOciArtifacts != nil {
		f.AcrOciArtifacts = append([]driver.OciArtifact(nil), in.AcrOciArtifacts...)
	}
}

// applyFhirAuth overlays a supplied authenticationConfiguration onto f. The stored
// defaults are preserved when a field is absent, so a partial PATCH never wipes the
// minted authority/audience.
func applyFhirAuth(f *driver.FhirService, in *driver.FhirInput) {
	if in.Authority != nil && *in.Authority != "" {
		f.Authority = *in.Authority
	}

	if in.Audience != nil && *in.Audience != "" {
		f.Audience = *in.Audience
	}

	if in.SmartProxyEnabled != nil {
		v := *in.SmartProxyEnabled
		f.SmartProxyEnabled = &v
	}
}

// GetFhir returns the FHIR service, or a NotFound error.
func (m *Mock) GetFhir(_ context.Context, sub, rg, workspace, name string) (driver.FhirService, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f, ok := m.fhir.Get(childKey(sub, rg, workspace, driver.FhirType, name))
	if !ok {
		return driver.FhirService{}, cerrors.Newf(cerrors.NotFound, "healthcareapis fhir service %q not found", name)
	}

	return cloneFhir(f), nil
}

// DeleteFhir removes the FHIR service, reporting whether it existed.
func (m *Mock) DeleteFhir(ctx context.Context, sub, rg, workspace, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.HealthcareApis/workspaces/fhirservices", workspace, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.fhir.Delete(childKey(sub, rg, workspace, driver.FhirType, name)), nil
}

// ListFhirByWorkspace returns every FHIR service under the workspace, sorted by
// name.
func (m *Mock) ListFhirByWorkspace(_ context.Context, sub, rg, workspace string) ([]driver.FhirService, error) {
	prefix := workspaceKey(sub, rg, workspace) + "/" + driver.FhirType + "/"

	return listChildren(m, m.fhir, sub, rg, workspace, prefix, cloneFhir, func(f *driver.FhirService) string { return f.Name })
}

// cloneFhir deep-copies a stored FHIR service so callers never alias the backing
// store.
func cloneFhir(f *driver.FhirService) driver.FhirService {
	out := *f
	out.Tags = maps.Clone(f.Tags)
	out.Identity = cloneIdentity(f.Identity)
	out.Cors = cloneCors(f.Cors)
	out.AcrLoginServers = append([]string(nil), f.AcrLoginServers...)
	out.AcrOciArtifacts = append([]driver.OciArtifact(nil), f.AcrOciArtifacts...)

	if f.SmartProxyEnabled != nil {
		v := *f.SmartProxyEnabled
		out.SmartProxyEnabled = &v
	}

	return out
}
