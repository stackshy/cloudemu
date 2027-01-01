package gqlschema

import "fmt"

// builtinScalars are the scalars every AppSync schema may reference without
// declaring them: the GraphQL spec scalars plus the AWS-specific ones.
//
//nolint:gochecknoglobals // immutable lookup set, read-only after init.
var builtinScalars = map[string]bool{
	"Int": true, "Float": true, "String": true, "Boolean": true, "ID": true,
	"AWSDate": true, "AWSTime": true, "AWSDateTime": true, "AWSTimestamp": true,
	"AWSEmail": true, "AWSJSON": true, "AWSURL": true, "AWSPhone": true, "AWSIPAddress": true,
}

// IsBuiltinScalar reports whether name is a scalar available in every schema.
func IsBuiltinScalar(name string) bool { return builtinScalars[name] }

// Validate runs the semantic checks AppSync applies to a schema and returns
// the first failure, or nil. Type references must resolve, names must be
// unique, object types need fields, and the root operation types must exist.
func Validate(s *Schema) error {
	seen := map[string]bool{}

	for i := range s.Definitions {
		d := &s.Definitions[i]

		if seen[d.Name] || builtinScalars[d.Name] {
			return semantic(d, "There can be only one type named %q", d.Name)
		}

		seen[d.Name] = true
	}

	for i := range s.Definitions {
		if err := ValidateDefinition(s, &s.Definitions[i]); err != nil {
			return err
		}
	}

	return validateRoots(s)
}

// ValidationError is a semantic schema failure.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return "Validation error: " + e.Msg }

func semantic(d *Definition, format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...) + fmt.Sprintf(" (line %d, column %d)", d.Line, d.Col)}
}

// ValidateDefinition checks one definition against the types declared in s.
func ValidateDefinition(s *Schema, d *Definition) error {
	known := func(name string) bool {
		_, ok := s.Lookup(name)

		return ok || builtinScalars[name]
	}

	switch d.Kind {
	case KindObject, KindInterface, KindInputObject:
		if len(d.Fields) == 0 {
			return semantic(d, "Type %q must define one or more fields", d.Name)
		}

		for i := range d.Fields {
			if err := checkField(d, &d.Fields[i], known); err != nil {
				return err
			}
		}

		return checkInterfaces(s, d)
	case KindEnum:
		if len(d.EnumValues) == 0 {
			return semantic(d, "Enum %q must define one or more values", d.Name)
		}
	case KindUnion:
		return checkUnion(s, d)
	case KindScalar:
	}

	return nil
}

func checkField(d *Definition, f *Field, known func(string) bool) error {
	if base := f.Type.Base(); !known(base) {
		return semantic(d, "Unknown type %q on field %s.%s", base, d.Name, f.Name)
	}

	for _, a := range f.Args {
		if base := a.Type.Base(); !known(base) {
			return semantic(d, "Unknown type %q on argument %s of field %s.%s", base, a.Name, d.Name, f.Name)
		}
	}

	return nil
}

func checkInterfaces(s *Schema, d *Definition) error {
	for _, name := range d.Interfaces {
		impl, ok := s.Lookup(name)
		if !ok || impl.Kind != KindInterface {
			return semantic(d, "Type %q implements %q, which is not a declared interface", d.Name, name)
		}
	}

	return nil
}

func checkUnion(s *Schema, d *Definition) error {
	if len(d.Members) == 0 {
		return semantic(d, "Union %q must include one or more member types", d.Name)
	}

	for _, name := range d.Members {
		m, ok := s.Lookup(name)
		if !ok || m.Kind != KindObject {
			return semantic(d, "Union %q member %q is not a declared object type", d.Name, name)
		}
	}

	return nil
}

func validateRoots(s *Schema) error {
	if s.Roots != nil {
		if s.Roots["query"] == "" {
			return &ValidationError{Msg: "schema definition must declare a query root type"}
		}

		for op, name := range s.Roots {
			d, ok := s.Lookup(name)
			if !ok || d.Kind != KindObject {
				return &ValidationError{Msg: fmt.Sprintf("%s root type %q is not a declared object type", op, name)}
			}
		}

		return nil
	}

	if _, ok := s.Lookup("Query"); !ok {
		return &ValidationError{Msg: "schema must define a Query type or a schema block with a query root"}
	}

	return nil
}
