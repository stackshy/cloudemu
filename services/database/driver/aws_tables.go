package driver

import "context"

// Throughput is a provisioned capacity in units.
type Throughput struct {
	Read, Write int64
}

// TableRequest is a DynamoDB CreateTable request: the table, and what the API
// checks but a table does not keep.
type TableRequest struct {
	Table TableConfig
	// KeyAttributes are the attributes the key schemas of the table and its
	// indexes name, in request order.
	KeyAttributes []string
	// IndexThroughput is the capacity of each entry of Table.GSIs.
	IndexThroughput []Throughput
}

// IndexUpdate creates or deletes one global secondary index. Neither does
// nothing.
type IndexUpdate struct {
	Create     *GSIConfig
	Throughput Throughput
	Delete     string
}

// TableUpdate is what a DynamoDB UpdateTable request says about capacity and
// indexes. An empty BillingMode and a nil Throughput leave them as they are.
type TableUpdate struct {
	BillingMode string
	Throughput  *Throughput
	Indexes     []IndexUpdate
	Attributes  []AttributeDef
}

// TableValidator is an OPTIONAL capability, discovered by type assertion: the
// checks of the DynamoDB table API. The portable CreateTable and CreateIndex
// take a table without attribute definitions or capacity.
type TableValidator interface {
	// ValidateTable checks a CreateTable request.
	ValidateTable(ctx context.Context, req *TableRequest) error
	// ValidateTableUpdate checks an UpdateTable request against the table.
	ValidateTableUpdate(ctx context.Context, table string, update *TableUpdate) error
}

// StreamFinder is an OPTIONAL capability, discovered by type assertion: AWS
// DynamoDB Streams names a stream by its ARN.
type StreamFinder interface {
	// FindStream returns the table whose enabled stream has the ARN.
	FindStream(ctx context.Context, streamArn string) (*TableConfig, error)
}

// ThroughputUpdater is an OPTIONAL capability, discovered by type assertion:
// AWS DynamoDB changes the billing mode and capacity of a table.
type ThroughputUpdater interface {
	UpdateThroughput(ctx context.Context, table, billingMode string, rcu, wcu int64) error
}

// AttributeDefinitionSyncer is an OPTIONAL capability, discovered by type
// assertion: it reconciles the attribute definitions of a table after an index
// was added or deleted.
type AttributeDefinitionSyncer interface {
	SyncAttributeDefinitions(ctx context.Context, table string, defs []AttributeDef) error
}

// TableSettingsUpdater is an OPTIONAL capability, discovered by type assertion:
// AWS DynamoDB changes the class and the deletion protection of a table.
type TableSettingsUpdater interface {
	UpdateTableSettings(ctx context.Context, table, tableClass string, deletionProtection *bool) error
}

// PITRController is an OPTIONAL capability, discovered by type assertion: AWS
// DynamoDB turns the continuous backups of a table on and off.
type PITRController interface {
	SetPITR(ctx context.Context, table string, enabled bool) error
	GetPITR(ctx context.Context, table string) (bool, error)
}

// PITRWindower is an OPTIONAL capability, discovered by type assertion: the
// times between which AWS DynamoDB can restore a table.
type PITRWindower interface {
	PITRWindow(ctx context.Context, table string) (earliest, latest float64, err error)
}
