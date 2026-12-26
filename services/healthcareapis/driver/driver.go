// Package driver defines the contract for Azure Health Data Services
// (Microsoft.HealthcareApis/workspaces): workspaces and their FHIR and DICOM
// services.
//
// The contract is the ARM control plane of Azure; AWS HealthLake has its own
// driver. A get, a create or a list under a missing workspace returns NotFound.
// A delete reports whether the resource existed, because ARM answers the delete
// of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.HealthcareApis"
	// WorkspaceType is the ARM workspace resource type segment.
	WorkspaceType = "workspaces"
	// FhirType is the ARM fhirservices child resource type segment.
	FhirType = "fhirservices"
	// DicomType is the ARM dicomservices child resource type segment.
	DicomType = "dicomservices"
)

// HealthcareAPIs manages the workspaces and their FHIR and DICOM services.
//
//cloudemu:primary
type HealthcareAPIs interface {
	// CreateOrUpdateWorkspace creates a new workspace or updates an existing one.
	// Computed fields (provisioningState, etag) are minted once at create and
	// preserved across updates. Location is immutable in real Azure and is
	// preserved on update. It returns the stored workspace and whether it was
	// newly created.
	CreateOrUpdateWorkspace(
		ctx context.Context, sub, rg, name, location string, in *WorkspaceInput,
	) (Workspace, bool, error)
	// GetWorkspace returns the workspace, or a NotFound error.
	GetWorkspace(ctx context.Context, sub, rg, name string) (Workspace, error)
	// DeleteWorkspace removes the workspace and cascades to every FHIR and DICOM service under it, reporting whether the workspace existed.
	DeleteWorkspace(ctx context.Context, sub, rg, name string) (bool, error)
	// ListWorkspacesByResourceGroup returns every workspace in the group, sorted by name.
	ListWorkspacesByResourceGroup(ctx context.Context, sub, rg string) ([]Workspace, error)
	// ListWorkspacesBySubscription returns every workspace in the subscription, sorted by name.
	ListWorkspacesBySubscription(ctx context.Context, sub string) ([]Workspace, error)
	// PurgeResourceGroup deletes every workspace and child service under sub/rg.
	// A resource-group delete calls it.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
	// CreateOrUpdateFhir creates a new FHIR service or updates an existing one under its parent workspace.
	// The parent workspace must exist: otherwise it returns a NotFound error. The
	// computed etag, provisioningState, identity ids and authentication defaults
	// are minted once at create and preserved across updates. It returns the
	// stored service and whether it was newly created.
	CreateOrUpdateFhir(
		ctx context.Context, sub, rg, workspace, name, location string, in *FhirInput,
	) (FhirService, bool, error)
	// GetFhir returns the FHIR service, or a NotFound error.
	GetFhir(ctx context.Context, sub, rg, workspace, name string) (FhirService, error)
	// DeleteFhir removes the FHIR service, reporting whether it existed.
	DeleteFhir(ctx context.Context, sub, rg, workspace, name string) (bool, error)
	// ListFhirByWorkspace returns every FHIR service under the workspace, sorted by name.
	ListFhirByWorkspace(ctx context.Context, sub, rg, workspace string) ([]FhirService, error)
	// CreateOrUpdateDicom creates a new DICOM service or updates an existing one under its parent workspace.
	// The parent workspace must exist: otherwise it returns a NotFound error. The
	// computed etag, provisioningState, serviceUrl, authentication defaults and
	// identity ids are minted once at create and preserved across updates. It
	// returns the stored service and whether it was newly created.
	CreateOrUpdateDicom(
		ctx context.Context, sub, rg, workspace, name, location string, in *DicomInput,
	) (DicomService, bool, error)
	// GetDicom returns the DICOM service, or a NotFound error.
	GetDicom(ctx context.Context, sub, rg, workspace, name string) (DicomService, error)
	// DeleteDicom removes the DICOM service, reporting whether it existed.
	DeleteDicom(ctx context.Context, sub, rg, workspace, name string) (bool, error)
	// ListDicomByWorkspace returns every DICOM service under the workspace, sorted by name.
	ListDicomByWorkspace(ctx context.Context, sub, rg, workspace string) ([]DicomService, error)
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a FHIR or DICOM service. Type is one
// of None, SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned".
// PrincipalID and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Cors is the CORS configuration of a FHIR or DICOM service. It round-trips
// verbatim; the pointer fields distinguish an explicit 0/false from an absent
// value.
type Cors struct {
	Origins          []string `json:"origins,omitempty"`
	Headers          []string `json:"headers,omitempty"`
	Methods          []string `json:"methods,omitempty"`
	MaxAge           *int     `json:"maxAge,omitempty"`
	AllowCredentials *bool    `json:"allowCredentials,omitempty"`
}

// Workspace is a stored Microsoft.HealthcareApis/workspaces resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type Workspace struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	PublicNetworkAccess string `json:"publicNetworkAccess"`

	// Computed, stable fields.
	Etag              string `json:"etag"`
	ProvisioningState string `json:"provisioningState"`
}

// ARMID returns the fully-qualified ARM resource id of the workspace.
func (w *Workspace) ARMID() string {
	return idgen.AzureID(w.Subscription, w.ResourceGroup, ProviderNamespace, WorkspaceType, w.Name)
}

// WorkspaceInput carries the mutable fields of a workspace create/update request.
// A nil pointer/map means "not supplied": the stored value is preserved, so a
// PATCH overlays only what it names.
type WorkspaceInput struct {
	Tags                map[string]string
	PublicNetworkAccess *string
}
