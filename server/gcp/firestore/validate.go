package firestore

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxResourceIDBytes = 1500
	autoIDLength       = 20
	autoIDAlphabet     = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

//nolint:gochecknoglobals // compiled patterns
var (
	reservedID  = regexp.MustCompile(`^__.*__$`)
	datastoreID = regexp.MustCompile(`^__id[0-9]+__$`)
)

var (
	errValueType   = errors.New("a Value must set exactly one known value type")
	errNestedArray = errors.New("an array value cannot directly contain another array value")
)

//nolint:gochecknoglobals // static set of the Value oneof members
var valueKeys = map[string]bool{
	"nullValue": true, "booleanValue": true, "integerValue": true, "doubleValue": true,
	"timestampValue": true, "stringValue": true, "bytesValue": true, "referenceValue": true,
	"geoPointValue": true, "arrayValue": true, "mapValue": true,
}

// UnmarshalJSON rejects a Value that carries no member or an unknown one, which
// would otherwise be stored silently as null.
func (v *value) UnmarshalJSON(b []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return err
	}

	if len(members) != 1 {
		return errValueType
	}

	for key := range members {
		if !valueKeys[key] {
			return fmt.Errorf("%w: unknown member %q", errValueType, key)
		}

		// NaN and the infinities travel as strings.
		if raw := members[key]; key == "doubleValue" && len(raw) > 0 && raw[0] == '"' {
			return v.unmarshalDoubleString(raw)
		}

		if key == "nullValue" { // sent as null, "NULL_VALUE" or 0
			null := nullValueName
			*v = value{NullValue: &null}

			return nil
		}
	}

	type plain value

	var out plain
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}

	if out.ArrayValue != nil {
		for i := range out.ArrayValue.Values {
			if out.ArrayValue.Values[i].ArrayValue != nil {
				return errNestedArray
			}
		}
	}

	*v = value(out)

	return nil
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

// MarshalJSON writes NaN and the infinities in their proto3 JSON string form,
// which encoding/json cannot emit as numbers.
//
//nolint:gocritic // hugeParam: a value receiver so values in maps marshal too
func (v value) MarshalJSON() ([]byte, error) {
	type plain value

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

	return json.Marshal(map[string]string{"doubleValue": name})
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

// autoID returns a random 20 character document id, the form Firestore assigns.
func autoID() string {
	buf := make([]byte, autoIDLength)
	_, _ = rand.Read(buf) // crypto/rand.Read never fails on supported platforms

	for i, b := range buf {
		buf[i] = autoIDAlphabet[int(b)%len(autoIDAlphabet)]
	}

	return string(buf)
}
