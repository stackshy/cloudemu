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
// (like Backuper): a provider that limits which documents and field transforms
// it stores implements it. Only the Firestore mock does, so it stays off the
// cross-cloud Database interface.
type DocumentValidator interface {
	// ValidateDocument checks the field names and values of a document before it
	// is stored.
	ValidateDocument(fields map[string]any) error
	// ValidateFieldTransforms checks field transforms before they are applied.
	ValidateFieldTransforms(transforms []FieldTransform) error
}
