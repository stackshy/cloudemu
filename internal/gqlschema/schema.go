package gqlschema

import "strings"

// Kind is a type-definition kind, named as in GraphQL introspection.
type Kind string

// Definition kinds.
const (
	KindScalar      Kind = "SCALAR"
	KindObject      Kind = "OBJECT"
	KindInterface   Kind = "INTERFACE"
	KindUnion       Kind = "UNION"
	KindEnum        Kind = "ENUM"
	KindInputObject Kind = "INPUT_OBJECT"
)

// TypeRef is a (possibly list or non-null wrapped) reference to a named type.
type TypeRef struct {
	Name    string   // set when Of is nil
	Of      *TypeRef // element type when List is set
	List    bool
	NonNull bool
}

// String renders the reference in SDL form, e.g. [Post!]!.
func (t *TypeRef) String() string {
	s := t.Name
	if t.List {
		s = "[" + t.Of.String() + "]"
	}

	if t.NonNull {
		s += "!"
	}

	return s
}

// Base returns the innermost named type.
func (t *TypeRef) Base() string {
	if t.Of != nil {
		return t.Of.Base()
	}

	return t.Name
}

// Arg is a field argument or an input-object field.
type Arg struct {
	Name string
	Type *TypeRef
}

// Field is an object, interface or input-object field.
type Field struct {
	Name string
	Args []Arg
	Type *TypeRef
}

// Definition is one named type definition. Source is the exact SDL text of the
// definition (including its description), so a schema can be re-emitted after
// individual types are added, replaced or removed.
type Definition struct {
	Kind        Kind
	Name        string
	Description string
	Source      string
	Fields      []Field
	Interfaces  []string
	Members     []string // union members
	EnumValues  []string
	Line, Col   int
}

// HasField reports whether an object or interface definition declares a field.
func (d *Definition) HasField(name string) bool {
	for i := range d.Fields {
		if d.Fields[i].Name == name {
			return true
		}
	}

	return false
}

// Schema is a parsed SDL document.
type Schema struct {
	Definitions []Definition
	// Roots maps an operation (query, mutation, subscription) to a type name
	// when a schema { ... } block is present.
	Roots      map[string]string
	SchemaText string // source of the schema block, if any
	Directives []string
	// DirectiveText holds the source of each directive definition.
	DirectiveText []string
}

// Lookup returns the definition with the given name.
func (s *Schema) Lookup(name string) (*Definition, bool) {
	for i := range s.Definitions {
		if s.Definitions[i].Name == name {
			return &s.Definitions[i], true
		}
	}

	return nil, false
}

// RootName returns the type name serving an operation: the schema block entry,
// else the conventional Query/Mutation/Subscription type when it exists.
func (s *Schema) RootName(op string) string {
	if s.Roots != nil {
		return s.Roots[op]
	}

	def := strings.ToUpper(op[:1]) + op[1:]
	if _, ok := s.Lookup(def); ok {
		return def
	}

	return ""
}

// SDL re-emits the document from its definition sources.
func (s *Schema) SDL() string {
	parts := make([]string, 0, len(s.Definitions)+len(s.DirectiveText)+1)
	if s.SchemaText != "" {
		parts = append(parts, s.SchemaText)
	}

	parts = append(parts, s.DirectiveText...)

	for i := range s.Definitions {
		parts = append(parts, s.Definitions[i].Source)
	}

	if len(parts) == 0 {
		return ""
	}

	return strings.Join(parts, "\n\n") + "\n"
}
