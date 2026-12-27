package driver

// FieldTransform is one change a document database computes itself while it
// writes a document, such as an increment.
type FieldTransform struct {
	Path     string   // the field path as the caller wrote it, used in errors
	Segments []string // the field names Path consists of
	Ops      []FieldTransformOp
}

// FieldTransformOp is one operation of a FieldTransform. Kind is the native
// name of the operation, for example "increment".
type FieldTransformOp struct {
	Kind    string
	Operand any // the native Go value; a []any for the array operations
}

// DocumentValidator is an OPTIONAL capability, discovered by type assertion
// (like Backuper): a provider that limits which ids, documents, field
// transforms and aggregations it accepts implements it. Only the Firestore mock does, so
// it stays off the cross-cloud Database interface.
type DocumentValidator interface {
	// ValidateResourceID checks one collection or document id of a path.
	ValidateResourceID(id string) error
	// ValidateDocument checks the field names and values of a document to store.
	ValidateDocument(fields map[string]any) error
	// ValidateFieldTransforms checks field transforms before they are applied.
	ValidateFieldTransforms(transforms []FieldTransform) error
	// ValidateAggregations checks the aggregations of a query before it runs.
	ValidateAggregations(aggregations []Aggregation) error
}

// Aggregation is what ValidateAggregations checks of one aggregation in a
// query.
type Aggregation struct {
	Alias     string // the name of its result, unique in the query
	CountUpTo *int64 // the bound of a count, nil when it has none
}
