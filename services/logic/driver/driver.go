// Package driver defines the contract for Azure Logic Apps, Consumption plan
// (Microsoft.Logic/workflows): the ARM control plane of the workflows.
//
// The definition of a workflow is stored as the caller sent it and never runs.
// Logic Apps is Azure-only; AWS Step Functions and GCP Workflows have their own
// drivers. A get or a change of a missing workflow returns NotFound. A delete
// reports whether it existed, because ARM answers the delete of an absent
// resource with success.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Logic"
	// ResourceType is the ARM resource type segment.
	ResourceType = "workflows"
	// defaultRegion is the fallback access-endpoint region segment when a
	// workflow has no location (never in practice: location is required).
	defaultRegion = "eastus"
	// versionWidth is the zero-padded digit count of a workflow version string;
	// real versions are 20-digit numeric tokens.
	versionWidth = 20
)

// Workflow states a caller may set. Real Azure additionally reports Completed,
// Deleted and NotSpecified, which are service-owned and rejected on write.
const (
	StateEnabled   = "Enabled"
	StateDisabled  = "Disabled"
	StateSuspended = "Suspended"
)

// Workflows manages the workflows.
//
//cloudemu:primary
type Workflows interface {
	// CreateOrUpdate creates a new workflow or replaces an existing one.
	// Computed fields (accessEndpoint, provisioningState, createdTime) are minted
	// at create and preserved on update. Location is immutable: another location
	// than the stored one is ErrLocationMismatch.
	// It returns the stored workflow and whether it was newly created.
	CreateOrUpdate(ctx context.Context, sub, rg, name string, in *Input) (Workflow, bool, error)
	// Update merge-patches an existing workflow in one atomic step.
	// A missing workflow is NotFound; an update never creates one.
	Update(ctx context.Context, sub, rg, name string, patch Patch) (Workflow, error)
	// Get returns the workflow, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (Workflow, error)
	// Enable sets a workflow's state to Enabled (POST .../enable).
	// A missing workflow is a NotFound error.
	Enable(ctx context.Context, sub, rg, name string) (Workflow, error)
	// Disable sets a workflow's state to Disabled (POST .../disable).
	// A missing workflow is a NotFound error.
	Disable(ctx context.Context, sub, rg, name string) (Workflow, error)
	// Delete removes the workflow, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every workflow in the given resource group, sorted by lowercased ARM id.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]Workflow, error)
	// ListBySubscription returns every workflow in the subscription, sorted by lowercased ARM id.
	ListBySubscription(ctx context.Context, sub string) ([]Workflow, error)
	// ListCallbackURL returns the URL that starts a workflow through one trigger.
	// It is stable across calls and a restart. A missing workflow, or a
	// definition without that trigger, is NotFound.
	ListCallbackURL(ctx context.Context, sub, rg, name, trigger string) (CallbackURL, error)
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a workflow. Type is one of
// SystemAssigned, UserAssigned or "SystemAssigned, UserAssigned". PrincipalID
// and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Workflow is a stored Microsoft.Logic/workflows resource. Subscription,
// ResourceGroup and Name preserve the caller's casing. Definition, Parameters,
// AccessControl and IntegrationAccount are opaque JSON echoed verbatim.
type Workflow struct {
	Subscription       string            `json:"subscription"`
	ResourceGroup      string            `json:"resourceGroup"`
	Name               string            `json:"name"`
	Location           string            `json:"location"`
	Tags               map[string]string `json:"tags,omitempty"`
	Identity           *Identity         `json:"identity,omitempty"`
	State              string            `json:"state"`
	Definition         json.RawMessage   `json:"definition,omitempty"`
	Parameters         json.RawMessage   `json:"parameters,omitempty"`
	AccessControl      json.RawMessage   `json:"accessControl,omitempty"`
	IntegrationAccount json.RawMessage   `json:"integrationAccount,omitempty"`
	// IntegrationServiceEnvironment and Sku are opaque resource references
	// ({"id":...} / {"name":...,"plan":{...}}) echoed verbatim.
	IntegrationServiceEnvironment json.RawMessage `json:"integrationServiceEnvironment,omitempty"`
	Sku                           json.RawMessage `json:"sku,omitempty"`
	AccessEndpoint                string          `json:"accessEndpoint"`
	ProvisioningState             string          `json:"provisioningState"`
	Revision                      uint64          `json:"revision"`
	CreatedTime                   time.Time       `json:"createdTime"`
	ChangedTime                   time.Time       `json:"changedTime"`
}

// ARMID returns the fully-qualified ARM resource id, with the canonical
// provider/type casing real Azure emits.
func (wf *Workflow) ARMID() string {
	return idgen.AzureID(wf.Subscription, wf.ResourceGroup, ProviderNamespace, ResourceType, wf.Name)
}

// Version returns the workflow's version token: a zero-padded, monotonically
// increasing number that moves on every PUT or PATCH.
func (wf *Workflow) Version() string {
	return fmt.Sprintf("%0*d", versionWidth, wf.Revision)
}

// Input carries the mutable fields of a create/update request. An empty State
// defaults to Enabled on create and keeps the stored state on update.
type Input struct {
	Location           string
	Tags               map[string]string
	Identity           *Identity
	State              string
	Definition         json.RawMessage
	Parameters         json.RawMessage
	AccessControl      json.RawMessage
	IntegrationAccount json.RawMessage

	IntegrationServiceEnvironment json.RawMessage
	Sku                           json.RawMessage
}

// Patch carries a PATCH (merge) request. A nil field keeps the stored value; a
// non-nil Tags map (empty included) replaces the tags, and a non-nil Identity
// replaces the identity (Type "None" detaches it). Location is immutable and so
// not patchable.
type Patch struct {
	Tags               map[string]string
	Identity           *Identity
	State              string
	Definition         json.RawMessage
	Parameters         json.RawMessage
	AccessControl      json.RawMessage
	IntegrationAccount json.RawMessage

	IntegrationServiceEnvironment json.RawMessage
	Sku                           json.RawMessage
}

// ErrLocationMismatch marks a write that names another location than the one the
// workflow was created in.
var ErrLocationMismatch = errors.New("workflow exists in another location")

// ErrInvalidDefinition is returned (unwrapped, an InvalidArgument) when a
// workflow definition is not a JSON object, so a wire layer can answer it with
// Azure's InvalidRequestContent code rather than a generic invalid parameter.
var ErrInvalidDefinition = cerrors.New(cerrors.InvalidArgument,
	"The request content is not valid: the workflow definition must be a JSON object.")
