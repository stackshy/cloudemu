package armtemplate

import (
	"strconv"
	"strings"
)

// Lower-case parameter type names as a template declares them.
const (
	tString       = "string"
	tSecureString = "securestring"
	tInt          = "int"
	tBool         = "bool"
	tObject       = "object"
	tSecureObject = "secureobject"
	tArray        = "array"
)

// Keys of a template resource or parameter definition that more than one
// file reads.
const (
	keyCopy       = "copy"
	keyProperties = "properties"
	keyID         = "id"
	keyName       = "name"
	keyType       = "type"
	keyResources  = "resources"
	keyDependsOn  = "dependsOn"

	keyProvisioningState = "provisioningState"
	stateSucceeded       = "Succeeded"
)

// paramTypes maps a declared (lower-case) type to the name ARM reports.
//
//nolint:gochecknoglobals // read-only table
var paramTypes = map[string]string{
	tString:       "String",
	tSecureString: "SecureString",
	tInt:          "Int",
	tBool:         "Bool",
	tObject:       "Object",
	tSecureObject: "SecureObject",
	tArray:        "Array",
}

// canonicalType returns the ARM name of a declared parameter or output type.
func canonicalType(t string) string {
	if n, ok := paramTypes[strings.ToLower(t)]; ok {
		return n
	}

	return t
}

func typeMatches(typ string, v any) bool {
	switch typ {
	case tString, tSecureString:
		_, ok := v.(string)
		return ok
	case tInt:
		_, ok := v.(int64)
		return ok
	case tBool:
		_, ok := v.(bool)
		return ok
	case tObject, tSecureObject:
		_, ok := v.(map[string]any)
		return ok
	case tArray:
		_, ok := v.([]any)
		return ok
	default:
		return false
	}
}

func paramInvalid(name, detail string) *Error {
	return invalid("The provided value for the template parameter '" + name + "' is not valid. " + detail)
}

func validateParam(name, typ string, def map[string]any, v any) error {
	if !typeMatches(typ, v) {
		return invalid("Template parameter '" + name + "' has the wrong type: expected " + canonicalType(typ) +
			" but got " + typeName(v) + ".")
	}

	if allowed, ok := def["allowedValues"].([]any); ok && !containsValue(allowed, v) {
		return paramInvalid(name, "The value "+quote(toStr(v))+" is not part of the allowed values.")
	}

	if i, ok := v.(int64); ok {
		return validateRange(name, def, i)
	}

	return validateLength(name, def, v)
}

func containsValue(list []any, v any) bool {
	for _, a := range list {
		if valuesEqual(a, v) {
			return true
		}
	}

	return false
}

func validateRange(name string, def map[string]any, i int64) error {
	if lo, has := def["minValue"].(int64); has && i < lo {
		return paramInvalid(name, "The value is less than the minimum "+strconv.FormatInt(lo, 10)+".")
	}

	if hi, has := def["maxValue"].(int64); has && i > hi {
		return paramInvalid(name, "The value is greater than the maximum "+strconv.FormatInt(hi, 10)+".")
	}

	return nil
}

func validateLength(name string, def map[string]any, v any) error {
	var n int64

	switch t := v.(type) {
	case string:
		n = int64(len(t))
	case []any:
		n = int64(len(t))
	default:
		return nil
	}

	if lo, has := def["minLength"].(int64); has && n < lo {
		return paramInvalid(name, "The length is shorter than the minimum length "+strconv.FormatInt(lo, 10)+".")
	}

	if hi, has := def["maxLength"].(int64); has && n > hi {
		return paramInvalid(name, "The length is longer than the maximum length "+strconv.FormatInt(hi, 10)+".")
	}

	return nil
}
