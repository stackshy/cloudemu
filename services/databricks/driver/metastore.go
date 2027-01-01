package driver

import "context"

// ReasonMetastoreDoesNotExist is the reason of the NotFound a Unity Catalog
// call answers in a workspace that no metastore is assigned to.
const ReasonMetastoreDoesNotExist = "MetastoreDoesNotExist"

// Metastores manages the Unity Catalog metastores of the account and which
// workspace uses which. A region has at most one: the first workspace of a
// region brings it along, and later ones there are assigned to it.
// It is an optional capability of a DataPlane, found by type assertion.
type Metastores interface {
	// CreateMetastore makes the metastore of a region, by default the region of
	// the calling workspace. A second one there is FailedPrecondition.
	CreateMetastore(ctx context.Context, workspaceID string, cfg MetastoreConfig) (*Metastore, error)
	GetMetastore(ctx context.Context, workspaceID, id string) (*Metastore, error)
	ListMetastores(ctx context.Context, workspaceID string) ([]Metastore, error)
	UpdateMetastore(ctx context.Context, workspaceID, id string, upd MetastoreUpdate) (*Metastore, error)
	// DeleteMetastore deletes a metastore and unassigns its workspaces. One that
	// still holds objects is FailedPrecondition unless force is set.
	DeleteMetastore(ctx context.Context, workspaceID, id string, force bool) error

	// CurrentMetastore returns the assignment of the calling workspace, and
	// MetastoreSummary the metastore itself.
	CurrentMetastore(ctx context.Context, workspaceID string) (*MetastoreAssignment, error)
	MetastoreSummary(ctx context.Context, workspaceID string) (*Metastore, error)

	// AssignMetastore gives the target workspace a metastore of its region, in
	// place of the one it has. An empty field of a keeps its value.
	AssignMetastore(ctx context.Context, workspaceID string, a MetastoreAssignment) error
	UnassignMetastore(ctx context.Context, workspaceID, target, metastoreID string) error
}

// Audit says who owns a Unity Catalog object and who made and changed it. The
// times are Unix milliseconds.
type Audit struct {
	Owner     string
	CreatedBy string
	UpdatedBy string
	CreatedAt int64
	UpdatedAt int64
}

// MetastoreConfig describes a new metastore.
type MetastoreConfig struct {
	Name                  string
	Region                string
	StorageRoot           string
	ExternalAccessEnabled bool
}

// MetastoreUpdate changes the fields that are not nil.
type MetastoreUpdate struct {
	NewName                          *string
	Owner                            *string
	StorageRootCredentialID          *string
	DeltaSharingScope                *string
	DeltaSharingOrganizationName     *string
	DeltaSharingTokenLifetimeSeconds *int64
	PrivilegeModelVersion            *string
	ExternalAccessEnabled            *bool
}

// Metastore is the top container of Unity Catalog objects.
type Metastore struct {
	ID                               string
	Name                             string
	Region                           string
	StorageRoot                      string
	StorageRootCredentialID          string
	DeltaSharingScope                string
	DeltaSharingOrganizationName     string
	DeltaSharingTokenLifetimeSeconds int64
	PrivilegeModelVersion            string
	ExternalAccessEnabled            bool
	Audit
}

// MetastoreAssignment is the metastore a workspace uses.
type MetastoreAssignment struct {
	WorkspaceID        string
	MetastoreID        string
	DefaultCatalogName string
}
