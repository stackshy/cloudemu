package driver

import "context"

// ReasonEntityNotFound is the reason of the NotFound error of a call on a
// database or table that does not exist.
const ReasonEntityNotFound = "EntityNotFound"

// Tables is the query data plane.
type Tables interface {
	// ResolveCluster finds the cluster a query host names, such as adx.eastus.
	// It returns its QueryDatabase.Cluster. The empty name is the default
	// cluster, for clients that name none. An unknown cluster is NotFound.
	ResolveCluster(ctx context.Context, name string) (string, error)
	// RunControlCommand runs a control command, such as .create table or
	// .show tables, on a database and returns its result tables. A command it
	// does not know is InvalidArgument.
	RunControlCommand(ctx context.Context, db QueryDatabase, command string) ([]Table, error)
	// RunQuery runs a query on a database. A query the emulator cannot run is
	// Unimplemented.
	RunQuery(ctx context.Context, db QueryDatabase, query string) (*Table, error)
}

// QueryDatabase names a database the way a query client does. Cluster is the
// cluster part of the query host, <name>.<region>, and the database must exist
// there. An empty Cluster is the default cluster, which has every database.
type QueryDatabase struct {
	Cluster string
	Name    string
}

// ColumnType is a Kusto scalar type, spelled with its Kusto name.
type ColumnType string

// The Kusto scalar types.
const (
	TypeString   ColumnType = "string"
	TypeLong     ColumnType = "long"
	TypeInt      ColumnType = "int"
	TypeReal     ColumnType = "real"
	TypeBool     ColumnType = "bool"
	TypeDateTime ColumnType = "datetime"
	TypeTimespan ColumnType = "timespan"
	TypeDynamic  ColumnType = "dynamic"
	TypeGUID     ColumnType = "guid"
	TypeDecimal  ColumnType = "decimal"
)

// dotNetString is the .NET name of a string column and of a type that is not
// known.
const dotNetString = "String"

// DataType returns the .NET type name Kusto reports next to a column type,
// such as Int64 for long.
func (t ColumnType) DataType() string {
	names := map[ColumnType]string{
		TypeString:   dotNetString,
		TypeLong:     "Int64",
		TypeInt:      "Int32",
		TypeReal:     "Double",
		TypeBool:     "Boolean",
		TypeDateTime: "DateTime",
		TypeTimespan: "TimeSpan",
		TypeDynamic:  "Object",
		TypeGUID:     "Guid",
		TypeDecimal:  "SqlDecimal",
	}

	if n, ok := names[t]; ok {
		return n
	}

	return dotNetString
}

// Column is a typed column.
type Column struct {
	Name string     `json:"name"`
	Type ColumnType `json:"type"`
}

// Table is a result table. Each row has one value per column.
type Table struct {
	Name    string
	Columns []Column
	Rows    [][]any
}
