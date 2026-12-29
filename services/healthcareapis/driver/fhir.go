package driver

import (
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// OciArtifact is one Open Container Initiative artifact entry in a FHIR service's
// acrConfiguration. All three fields round-trip verbatim.
type OciArtifact struct {
	LoginServer string `json:"loginServer,omitempty"`
	ImageName   string `json:"imageName,omitempty"`
	Digest      string `json:"digest,omitempty"`
}

// FhirService is a stored Microsoft.HealthcareApis/workspaces/fhirservices child
// resource. It is keyed under its parent workspace; deleting the workspace
// cascades to it.
type FhirService struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	WorkspaceName string            `json:"workspaceName"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	Kind                string        `json:"kind"`
	Identity            *Identity     `json:"identity,omitempty"`
	Authority           string        `json:"authority"`
	Audience            string        `json:"audience"`
	SmartProxyEnabled   *bool         `json:"smartProxyEnabled,omitempty"`
	Cors                *Cors         `json:"cors,omitempty"`
	ExportStorageName   string        `json:"exportStorageName,omitempty"`
	AcrLoginServers     []string      `json:"acrLoginServers,omitempty"`
	AcrOciArtifacts     []OciArtifact `json:"acrOciArtifacts,omitempty"`
	PublicNetworkAccess string        `json:"publicNetworkAccess"`

	// Computed, stable fields.
	Etag              string `json:"etag"`
	ProvisioningState string `json:"provisioningState"`
}

// ARMID returns the fully-qualified ARM resource id of the FHIR service, nested
// under its parent workspace.
func (f *FhirService) ARMID() string {
	return idgen.AzureID(f.Subscription, f.ResourceGroup, ProviderNamespace, WorkspaceType, f.WorkspaceName) +
		"/" + FhirType + "/" + f.Name
}

// FhirInput carries the mutable fields of a FHIR service create/update request.
// A nil pointer/slice means "not supplied": the stored value is preserved, so a
// PATCH overlays only what it names.
type FhirInput struct {
	Tags                map[string]string
	Kind                *string
	Identity            *Identity
	Authority           *string
	Audience            *string
	SmartProxyEnabled   *bool
	Cors                *Cors
	ExportStorageName   *string
	AcrLoginServers     []string
	AcrOciArtifacts     []OciArtifact
	PublicNetworkAccess *string
}
