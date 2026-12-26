// Package driver holds the types of Azure Chaos Studio
// (Microsoft.Chaos/experiments) implementations: experiments and the input that
// writes one. It is an Azure-only service, so it has a single provider
// implementation.
package driver

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Chaos"
	// ResourceType is the ARM resource type segment.
	ResourceType = "experiments"
)

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to an experiment. Type is one of
// SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned". PrincipalID and
// TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Experiment is a stored Microsoft.Chaos/experiments resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read. Selectors and Steps are held
// verbatim as raw JSON so the nested blocks round-trip exactly.
type Experiment struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	// Writable properties, carried verbatim as raw JSON arrays.
	Selectors json.RawMessage `json:"selectors,omitempty"`
	Steps     json.RawMessage `json:"steps,omitempty"`

	// Computed, stable field.
	ProvisioningState string `json:"provisioningState"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *Experiment) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// Input carries the mutable fields of a create/update request. A nil pointer or
// nil raw message means "not supplied" (preserve existing), so a PATCH overlays
// only what it names.
type Input struct {
	Tags      map[string]string
	Identity  *Identity
	Selectors json.RawMessage
	Steps     json.RawMessage
}
