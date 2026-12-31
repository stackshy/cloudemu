package driver

import (
	"context"
	"encoding/json"
)

// UnityCatalogs manages the catalogs, schemas and tables of the metastore that
// a workspace is assigned to, so workspaces of one metastore share them. In a
// workspace without a metastore every call is NotFound with
// ReasonMetastoreDoesNotExist. A full name is "catalog.schema" or
// "catalog.schema.table".
// It is an optional capability of a DataPlane, found by type assertion.
type UnityCatalogs interface {
	// CreateCatalog also makes the catalog's schema "default".
	CreateCatalog(ctx context.Context, workspaceID string, cfg CatalogConfig) (*Catalog, error)
	GetCatalog(ctx context.Context, workspaceID, name string) (*Catalog, error)
	ListCatalogs(ctx context.Context, workspaceID string) ([]Catalog, error)
	UpdateCatalog(ctx context.Context, workspaceID, name string, upd CatalogUpdate) (*Catalog, error)
	// DeleteCatalog deletes a catalog. One that has schemas is
	// FailedPrecondition unless force is set.
	DeleteCatalog(ctx context.Context, workspaceID, name string, force bool) error

	CreateSchema(ctx context.Context, workspaceID string, cfg SchemaConfig) (*Schema, error)
	GetSchema(ctx context.Context, workspaceID, fullName string) (*Schema, error)
	// ListSchemas lists the schemas of a catalog, or all for "".
	ListSchemas(ctx context.Context, workspaceID, catalog string) ([]Schema, error)
	UpdateSchema(ctx context.Context, workspaceID, fullName string, upd SchemaUpdate) (*Schema, error)
	// DeleteSchema deletes a schema. One that has tables or volumes is
	// FailedPrecondition unless force is set.
	DeleteSchema(ctx context.Context, workspaceID, fullName string, force bool) error

	CreateTable(ctx context.Context, workspaceID string, cfg TableConfig) (*Table, error)
	GetTable(ctx context.Context, workspaceID, fullName string) (*Table, error)
	// ListTables lists the tables of a catalog and schema; "" is any.
	ListTables(ctx context.Context, workspaceID, catalog, schema string) ([]Table, error)
	DeleteTable(ctx context.Context, workspaceID, fullName string) error
}

// CatalogConfig describes a new catalog.
type CatalogConfig struct {
	Name           string
	Comment        string
	StorageRoot    string
	ConnectionName string
	ProviderName   string
	ShareName      string
	Properties     map[string]string
	Options        map[string]string
}

// CatalogUpdate changes the fields that are not nil. A map replaces the old one.
type CatalogUpdate struct {
	NewName                *string
	Comment                *string
	Owner                  *string
	IsolationMode          *string
	PredictiveOptimization *string
	Properties             map[string]string
	Options                map[string]string
}

// Catalog is a Unity Catalog catalog.
type Catalog struct {
	CatalogConfig
	MetastoreID            string
	IsolationMode          string
	PredictiveOptimization string
	Audit
}

// SchemaConfig describes a new schema.
type SchemaConfig struct {
	Name        string
	CatalogName string
	Comment     string
	StorageRoot string
	Properties  map[string]string
}

// SchemaUpdate changes the fields that are not nil.
type SchemaUpdate struct {
	NewName                *string
	Comment                *string
	Owner                  *string
	PredictiveOptimization *string
	Properties             map[string]string
}

// Schema is a schema of a catalog.
type Schema struct {
	SchemaConfig
	ID                     string
	MetastoreID            string
	PredictiveOptimization string
	Audit
}

// FullName returns "catalog.schema".
func (s *Schema) FullName() string { return s.CatalogName + "." + s.Name }

// TableConfig describes a new table. Columns is the JSON list of its columns.
type TableConfig struct {
	Name             string
	CatalogName      string
	SchemaName       string
	Comment          string
	TableType        string
	DataSourceFormat string
	StorageLocation  string
	Columns          json.RawMessage `json:",omitempty"`
	Properties       map[string]string
}

// Table is a table of a schema.
type Table struct {
	TableConfig
	ID          string
	MetastoreID string
	Audit
}

// FullName returns "catalog.schema.table".
func (t *Table) FullName() string { return t.CatalogName + "." + t.SchemaName + "." + t.Name }
