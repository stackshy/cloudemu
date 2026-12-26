package firestore

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxResourceIDBytes = 1500
	maxFieldNameBytes  = 1500
	maxLatitude        = 90
	maxLongitude       = 180
	autoIDLength       = 20
	autoIDAlphabet     = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

	keyNullValue   = "nullValue"
	keyDoubleValue = "doubleValue"
	jsonNull       = "null"

	// A map holding vectorTypeKey with the value vectorTypeName is a vector, the
	// one use of a reserved field name a client may store.
	vectorTypeKey  = "__type__"
	vectorTypeName = "__vector__"
)

var (
	reservedID  = regexp.MustCompile(`^__.*__$`) // also reserved as a field name
	datastoreID = regexp.MustCompile(`^__id\d+__$`)
)

var (
	errValueType   = errors.New("a Value must set exactly one known value type")
	errNestedArray = errors.New("an array value cannot directly contain another array value")
	errValueText   = errors.New("invalid scalar value")
)

//nolint:gochecknoglobals // static set of the Value oneof members
var valueKeys = map[string]bool{
	keyNullValue: true, "booleanValue": true, "integerValue": true, keyDoubleValue: true,
	"timestampValue": true, "stringValue": true, "bytesValue": true, "referenceValue": true,
	"geoPointValue": true, "arrayValue": true, "mapValue": true,
}

// UnmarshalJSON rejects a Value that carries no member, an unknown one or an
// unreadable scalar, which would otherwise be stored as null or as a string.
func (v *value) UnmarshalJSON(b []byte) error {
	key, raw, err := singleMember(b)
	if err != nil {
		return err
	}

	// NaN and the infinities travel as strings.
	if key == keyDoubleValue && len(raw) > 0 && raw[0] == '"' {
		return v.unmarshalDoubleString(raw)
	}

	if key == keyNullValue { // sent as null, "NULL_VALUE" or 0
		null := nullValueName
		*v = value{NullValue: &null}

		return nil
	}

	type plain value

	var out plain
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}

	*v = value(out)

	return v.checkContents()
}

// singleMember returns the one oneof member a Value object sets.
func singleMember(b []byte) (string, json.RawMessage, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return "", nil, err
	}

	if len(members) != 1 {
		return "", nil, errValueType
	}

	for key, raw := range members {
		if !valueKeys[key] {
			return "", nil, fmt.Errorf("%w: unknown member %q", errValueType, key)
		}

		return key, raw, nil
	}

	return "", nil, errValueType
}

// checkContents rejects scalar text that does not parse and nested arrays.
func (v *value) checkContents() error {
	var err error

	switch {
	case v.IntegerValue != nil:
		_, err = strconv.ParseInt(*v.IntegerValue, 10, 64)
	case v.TimestampValue != nil:
		_, err = time.Parse(time.RFC3339Nano, *v.TimestampValue)
	case v.BytesValue != nil:
		_, err = decodeBytes(*v.BytesValue)
	case v.ArrayValue != nil:
		for i := range v.ArrayValue.Values {
			if v.ArrayValue.Values[i].ArrayValue != nil {
				return errNestedArray
			}
		}
	}

	if err != nil {
		return fmt.Errorf("%w: %w", errValueText, err)
	}

	return nil
}

// decodeBytes reads base64 as proto3 JSON allows it: standard or URL-safe,
// padded or not.
func decodeBytes(s string) ([]byte, error) {
	s = strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(s, "="))

	return base64.RawStdEncoding.DecodeString(s)
}

func (v *value) unmarshalDoubleString(raw json.RawMessage) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}

	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}

	*v = value{DoubleValue: &f}

	return nil
}

// MarshalJSON writes a null as JSON null, as Firestore does, and NaN and the
// infinities in their proto3 JSON string form, which encoding/json cannot emit
// as numbers.
//
//nolint:gocritic // hugeParam: a value receiver so values in maps marshal too
func (v value) MarshalJSON() ([]byte, error) {
	type plain value

	if v.NullValue != nil {
		return json.Marshal(map[string]any{keyNullValue: nil})
	}

	if v.DoubleValue == nil || (!math.IsNaN(*v.DoubleValue) && !math.IsInf(*v.DoubleValue, 0)) {
		return json.Marshal(plain(v))
	}

	name := "NaN"

	switch {
	case math.IsInf(*v.DoubleValue, 1):
		name = "Infinity"
	case math.IsInf(*v.DoubleValue, -1):
		name = "-Infinity"
	}

	return json.Marshal(map[string]string{keyDoubleValue: name})
}

// validatePageSize checks the pageSize of a JSON request body.
func validatePageSize(n int32) *apiError {
	if n < 0 {
		return invalidArgument(fmt.Sprintf("invalid pageSize %d: must not be negative", n))
	}

	return nil
}

// validateResourceID applies the document and collection id rules.
func validateResourceID(id string) *apiError {
	switch {
	case id == "." || id == "..":
		return invalidArgument(fmt.Sprintf("Resource id %q is invalid.", id))
	case len(id) > maxResourceIDBytes:
		return invalidArgument(fmt.Sprintf("Resource id is longer than %d bytes.", maxResourceIDBytes))
	case reservedID.MatchString(id) && !datastoreID.MatchString(id):
		return invalidArgument(fmt.Sprintf("Resource id %q is invalid because it is reserved.", id))
	default:
		return nil
	}
}

// validateDocumentPath checks every id segment of a collection path and, when
// present, the document id.
func validateDocumentPath(collection, id string) *apiError {
	segs := strings.Split(collection, "/")
	if id != "" {
		segs = append(segs, id)
	}

	for _, s := range segs {
		if err := validateResourceID(s); err != nil {
			return err
		}
	}

	return nil
}

// validateFields checks the field names and values of a document, or of a map
// value at the field path parent, before they are stored.
func validateFields(parent string, fields map[string]value) *apiError {
	for _, name := range slices.Sorted(maps.Keys(fields)) { // sorted so the error is stable
		v := fields[name]

		if !isVectorType(parent, name, &v) {
			if err := validateFieldName(parent, name); err != nil {
				return err
			}
		}

		if err := validateValue(joinFieldPath(parent, name), &v); err != nil {
			return err
		}
	}

	return nil
}

// validateFieldName applies the field name rules. parent is the path of the map
// holding the field, empty for a top-level field.
func validateFieldName(parent, name string) *apiError {
	in := ""
	if parent != "" {
		in = fmt.Sprintf(" in %q", parent)
	}

	switch {
	case name == "":
		return invalidArgument(fmt.Sprintf("Field name%s cannot be empty.", in))
	case len(name) > maxFieldNameBytes:
		return invalidArgument(fmt.Sprintf("Field name%s is longer than %d bytes.", in, maxFieldNameBytes))
	case reservedID.MatchString(name):
		return invalidArgument(fmt.Sprintf("Field name %q%s is invalid because it is reserved.", name, in))
	default:
		return nil
	}
}

// isVectorType reports whether a field is the type marker of a vector, which is
// always a map value and never the document itself.
func isVectorType(parent, name string, v *value) bool {
	return parent != "" && name == vectorTypeKey && v.StringValue != nil && *v.StringValue == vectorTypeName
}

// validateValue checks the value of the field at path and everything nested in
// it.
func validateValue(path string, v *value) *apiError {
	switch {
	case v.GeoPointValue != nil:
		return validateGeoPoint(path, v.GeoPointValue)
	case v.MapValue != nil:
		return validateFields(path, v.MapValue.Fields)
	case v.ArrayValue != nil:
		return validateElements(path, v.ArrayValue)
	default:
		return nil
	}
}

func validateElements(path string, arr *arrayValue) *apiError {
	for i := range arr.Values {
		if err := validateValue(fmt.Sprintf("%s[%d]", path, i), &arr.Values[i]); err != nil {
			return err
		}
	}

	return nil
}

func validateGeoPoint(path string, g *geoPoint) *apiError {
	switch {
	case math.Abs(g.Latitude) > maxLatitude:
		return invalidArgument(fmt.Sprintf("Field %q has latitude %v, which is not between -%d and %d.",
			path, g.Latitude, maxLatitude, maxLatitude))
	case math.Abs(g.Longitude) > maxLongitude:
		return invalidArgument(fmt.Sprintf("Field %q has longitude %v, which is not between -%d and %d.",
			path, g.Longitude, maxLongitude, maxLongitude))
	default:
		return nil
	}
}

// joinFieldPath extends a field path for an error message.
func joinFieldPath(parent, name string) string {
	if parent == "" {
		return name
	}

	return parent + "." + name
}

// autoID returns a random 20 character document id, the form Firestore assigns.
func autoID() string {
	buf := make([]byte, autoIDLength)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails on supported platforms

	for i, b := range buf {
		buf[i] = autoIDAlphabet[int(b)%len(autoIDAlphabet)]
	}

	return string(buf)
}
