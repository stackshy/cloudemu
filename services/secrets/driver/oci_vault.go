package driver

import "context"

// OCINoEtagMatch is the reason of a FailedPrecondition error for an if-match
// that is not the resource's current etag. An OCI if-match of * matches any
// etag, and an empty one is unconditional.
const OCINoEtagMatch = "NoEtagMatch"

// OCIVaultSpec describes an OCI vault to create.
type OCIVaultSpec struct {
	CompartmentID string
	DisplayName   string
	// VaultType is DEFAULT or VIRTUAL_PRIVATE; empty means DEFAULT.
	VaultType    string
	FreeformTags map[string]string
	// Unsupported names the fields of the request that CloudEmu does not model.
	// A request with one is refused.
	Unsupported []string
}

// OCIVaultUpdate carries the mutable fields of an OCI vault or key. A nil field
// leaves the stored value alone.
type OCIVaultUpdate struct {
	DisplayName  *string
	FreeformTags map[string]string
	// IfMatch, when set, must equal the stored etag.
	IfMatch string
	// KeyShape is a new shape for a key, whose shape is fixed when it is made.
	KeyShape *OCIKeyShape
	// Unsupported names the fields of the request that CloudEmu does not model.
	// A request with one is refused.
	Unsupported []string
}

// OCIVaultInfo describes an OCI vault.
type OCIVaultInfo struct {
	ID            string
	CompartmentID string
	DisplayName   string
	VaultType     string
	WrappingKeyID string
	// EndpointLabel is the short host label a vault's endpoints can lead
	// with. The wire layer renders the endpoints against its own address.
	EndpointLabel  string
	LifecycleState string
	TimeCreated    string
	TimeOfDeletion string
	Etag           string
	FreeformTags   map[string]string
}

// OCIVaults is an optional capability: the vaults of OCI Vault, which the
// portable interface has no container above a secret for. A deletion is only
// ever scheduled, and an ifMatch is the if-match precondition of the call.
// providers/oci/vault implements it.
type OCIVaults interface {
	CreateVault(ctx context.Context, spec *OCIVaultSpec) (*OCIVaultInfo, error)
	GetVault(ctx context.Context, id string) (*OCIVaultInfo, error)
	ListVaults(ctx context.Context, compartmentID string) ([]OCIVaultInfo, error)
	UpdateVault(ctx context.Context, id string, upd OCIVaultUpdate) (*OCIVaultInfo, error)
	// ScheduleVaultDeletion schedules the vault and its keys for deletion at
	// the RFC 3339 time at, 7 to 30 days out. Empty means 30 days.
	ScheduleVaultDeletion(ctx context.Context, id, at, ifMatch string) (*OCIVaultInfo, error)
	CancelVaultDeletion(ctx context.Context, id, ifMatch string) (*OCIVaultInfo, error)
	ChangeVaultCompartment(ctx context.Context, id, compartmentID, ifMatch string) (etag string, err error)
	// VaultIDByLabel returns the vault whose OCIVaultInfo.EndpointLabel is
	// label. The wire layer uses it to route a request by its host.
	VaultIDByLabel(ctx context.Context, label string) (id string, found bool)
}
