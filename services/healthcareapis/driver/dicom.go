package driver

import (
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// DicomService is a stored Microsoft.HealthcareApis/workspaces/dicomservices child
// resource. It is keyed under its parent workspace; deleting the workspace
// cascades to it. Its authenticationConfiguration (authority, audiences) and
// serviceUrl are read-only computed fields real Azure mints: they are stamped
// once at create and stay byte-stable across reads.
type DicomService struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	WorkspaceName string            `json:"workspaceName"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	Identity            *Identity `json:"identity,omitempty"`
	Cors                *Cors     `json:"cors,omitempty"`
	PublicNetworkAccess string    `json:"publicNetworkAccess"`

	// Computed, stable fields.
	Etag              string   `json:"etag"`
	ProvisioningState string   `json:"provisioningState"`
	ServiceURL        string   `json:"serviceUrl"`
	Authority         string   `json:"authority"`
	Audiences         []string `json:"audiences"`
}

// ARMID returns the fully-qualified ARM resource id of the DICOM service, nested
// under its parent workspace.
func (d *DicomService) ARMID() string {
	return idgen.AzureID(d.Subscription, d.ResourceGroup, ProviderNamespace, WorkspaceType, d.WorkspaceName) +
		"/" + DicomType + "/" + d.Name
}

// DicomInput carries the mutable fields of a DICOM service create/update request.
// A nil pointer/map means "not supplied": the stored value is preserved, so a
// PATCH overlays only what it names.
type DicomInput struct {
	Tags                map[string]string
	Identity            *Identity
	Cors                *Cors
	PublicNetworkAccess *string
}
