package kms

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Cloud KMS enums are transmitted on the wire as either the canonical STRING
// name (REST / Terraform) or the protobuf INTEGER value (GAPIC gRPC-transcoded
// clients). An int is normalized to the same canonical name a string request
// would carry, and both round-trip to the STRING form real Cloud KMS emits.

// rawEnum captures an enum field that arrives on the wire as either a JSON
// string (canonical name) or a JSON number (protobuf value). It defers
// name resolution to normalize, which knows the field's value table.
type rawEnum struct {
	str   string
	num   int32
	isNum bool
	set   bool
}

// UnmarshalJSON accepts a quoted enum name or a bare integer.
func (e *rawEnum) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == jsonNull {
		return nil
	}

	e.set = true

	if s[0] == '"' {
		return json.Unmarshal(b, &e.str)
	}

	e.isNum = true

	return json.Unmarshal(b, &e.num)
}

// normalize resolves the raw token to a canonical enum name using the field's
// value table. present reports whether the field was supplied at all; ok
// reports whether the supplied token names a known enum value.
func (e rawEnum) normalize(names map[int32]string) (canonical string, ok, present bool) {
	if !e.set {
		return "", false, false
	}

	if e.isNum {
		name, exists := names[e.num]
		return name, exists, true
	}

	up := strings.ToUpper(strings.TrimSpace(e.str))
	for _, name := range names {
		if name == up {
			return up, true, true
		}
	}

	return "", false, true
}

// name is the canonical name of e, empty when the field is absent. A token the
// enum does not know stays as the client sent it, for the provider to refuse.
func (e rawEnum) name(names map[int32]string) string {
	name, ok, present := e.normalize(names)
	if ok || !present {
		return name
	}

	if e.isNum {
		return strconv.Itoa(int(e.num))
	}

	return strconv.Quote(e.str)
}
