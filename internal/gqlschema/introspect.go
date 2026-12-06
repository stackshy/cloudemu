package gqlschema

import (
	"encoding/json"
	"sort"
)

// Introspection object keys.
const (
	keyKind        = "kind"
	keyName        = "name"
	keyDescription = "description"
	keyOfType      = "ofType"
	keyDeprecated  = "isDeprecated"
	keyDepReason   = "deprecationReason"
	keyEnumValues  = "enumValues"
	keyFields      = "fields"
	keyInterfaces  = "interfaces"
	keyInputFields = "inputFields"
	keyPossible    = "possibleTypes"
	keyType        = kwType
	kindList       = "LIST"
	kindNonNull    = "NON_NULL"
)

type obj = map[string]any

func nullable(s string) any {
	if s == "" {
		return nil
	}

	return s
}

func refToJSON(t *TypeRef) obj {
	var base obj

	if t.List {
		base = obj{keyKind: kindList, keyName: nil, keyOfType: refToJSON(t.Of)}
	} else {
		base = obj{keyKind: string(KindScalar), keyName: t.Name, keyOfType: nil}
	}

	if t.NonNull {
		return obj{keyKind: kindNonNull, keyName: nil, keyOfType: base}
	}

	return base
}

// namedRef refers to a defined type by name with its real kind.
func namedRef(s *Schema, name string) obj {
	kind := KindScalar

	if d, ok := s.Lookup(name); ok {
		kind = d.Kind
	}

	return obj{keyKind: string(kind), keyName: name, keyOfType: nil}
}

func inputValueJSON(name string, t *TypeRef) obj {
	return obj{keyName: name, keyDescription: nil, keyType: refToJSON(t), "defaultValue": nil}
}

func refList(s *Schema, names []string) []any {
	out := make([]any, 0, len(names))
	for _, n := range names {
		out = append(out, namedRef(s, n))
	}

	return out
}

func fieldsJSON(d *Definition) []any {
	fields := make([]any, 0, len(d.Fields))

	for i := range d.Fields {
		f := &d.Fields[i]
		args := make([]any, 0, len(f.Args))

		for _, a := range f.Args {
			args = append(args, inputValueJSON(a.Name, a.Type))
		}

		fields = append(fields, obj{
			keyName: f.Name, keyDescription: nil, "args": args, keyType: refToJSON(f.Type),
			keyDeprecated: false, keyDepReason: nil,
		})
	}

	return fields
}

func enumValuesJSON(d *Definition) []any {
	vals := make([]any, 0, len(d.EnumValues))
	for _, v := range d.EnumValues {
		vals = append(vals, obj{keyName: v, keyDescription: nil, keyDeprecated: false, keyDepReason: nil})
	}

	return vals
}

func inputFieldsJSON(d *Definition) []any {
	in := make([]any, 0, len(d.Fields))
	for i := range d.Fields {
		in = append(in, inputValueJSON(d.Fields[i].Name, d.Fields[i].Type))
	}

	return in
}

func bareType(kind, name, desc string) obj {
	return obj{
		keyKind: kind, keyName: name, keyDescription: nullable(desc),
		keyFields: nil, keyInputFields: nil, keyInterfaces: nil, keyEnumValues: nil, keyPossible: nil,
	}
}

// IntrospectType renders one definition as a GraphQL introspection __Type
// object.
func IntrospectType(s *Schema, d *Definition) map[string]any {
	out := bareType(string(d.Kind), d.Name, d.Description)

	switch d.Kind {
	case KindObject, KindInterface:
		out[keyFields], out[keyInterfaces] = fieldsJSON(d), refList(s, d.Interfaces)
	case KindInputObject:
		out[keyInputFields] = inputFieldsJSON(d)
	case KindEnum:
		out[keyEnumValues] = enumValuesJSON(d)
	case KindUnion:
		out[keyPossible] = refList(s, d.Members)
	case KindScalar:
	}

	return out
}

// IntrospectionJSON renders the schema as the JSON result of a standard
// introspection query ({"data":{"__schema":{...}}}).
func IntrospectionJSON(s *Schema) ([]byte, error) {
	types := make([]any, 0, len(s.Definitions)+len(builtinScalars))

	for i := range s.Definitions {
		types = append(types, IntrospectType(s, &s.Definitions[i]))
	}

	names := make([]string, 0, len(builtinScalars))
	for n := range builtinScalars {
		names = append(names, n)
	}

	sort.Strings(names)

	for _, n := range names {
		types = append(types, bareType(string(KindScalar), n, ""))
	}

	root := func(op string) any {
		if n := s.RootName(op); n != "" {
			return obj{keyName: n}
		}

		return nil
	}

	return json.Marshal(obj{"data": obj{"__schema": obj{
		"queryType": root(opQuery), "mutationType": root(opMutation), "subscriptionType": root(opSubscription),
		"types": types, "directives": []any{},
	}}})
}
