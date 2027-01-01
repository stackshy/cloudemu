package driver

import "context"

// ItemProjection picks the attributes a read returns. An empty Expression
// returns all of them, and Names holds its #name placeholders.
type ItemProjection struct {
	Expression string
	Names      map[string]string
}

// BatchWrite is one entry of a BatchWriteItem request: an item to put, or the
// key of an item to delete. An entry with neither does nothing.
type BatchWrite struct {
	Put    map[string]any
	Delete map[string]any
}

// BatchGet is what a BatchGetItem request reads from one table.
type BatchGet struct {
	Keys       []map[string]any
	Projection ItemProjection
}

// TransactGet is one read of a TransactGetItems request.
type TransactGet struct {
	Table      string
	Key        map[string]any
	Projection ItemProjection
}

// TableBatcher is an OPTIONAL capability, discovered by type assertion: the
// requests of AWS DynamoDB that touch many items, in one or more tables.
type TableBatcher interface {
	// BatchWriteTables applies the entries of each table. Every entry is checked
	// before the first one is written.
	BatchWriteTables(ctx context.Context, tables map[string][]BatchWrite) error
	// BatchGetTables returns the items found in each table.
	BatchGetTables(ctx context.Context, tables map[string]BatchGet) (map[string][]map[string]any, error)
	// TransactGet returns one item per read, in order: nil when the read is nil
	// or its item does not exist.
	TransactGet(ctx context.Context, reads []*TransactGet) ([]map[string]any, error)
}
