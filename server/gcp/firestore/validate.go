package firestore

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	maxResourceIDBytes = 1500
	autoIDLength       = 20
	autoIDAlphabet     = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

	keyNullValue   = "nullValue"
	keyDoubleValue = "doubleValue"
	jsonNull       = "null"
)

var (
	reservedID  = regexp.MustCompile(`^__.*__$`)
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

// validateDocument asks the backing store whether it accepts the fields of a
// document.
func (h *Handler) validateDocument(fields map[string]any) *apiError {
	v, ok := h.db.(dbdriver.DocumentValidator)
	if !ok {
		return nil
	}

	if err := v.ValidateDocument(fields); err != nil {
		return errFromDriver(err)
	}

	return nil
}

// validateTransforms asks the backing store whether it accepts field
// transforms, so applyTransforms only sees ones it can apply.
func (h *Handler) validateTransforms(transforms []fieldTransform) *apiError {
	v, ok := h.db.(dbdriver.DocumentValidator)
	if !ok {
		return nil
	}

	native := make([]dbdriver.FieldTransform, len(transforms))
	for i := range transforms {
		native[i] = transforms[i].native()
	}

	if err := v.ValidateFieldTransforms(native); err != nil {
		return errFromDriver(err)
	}

	return nil
}

// validateAggregations asks the backing store whether it accepts the
// aggregations of a query, named by aliases.
func (h *Handler) validateAggregations(aggs []aggregation, aliases []string) *apiError {
	v, ok := h.db.(dbdriver.DocumentValidator)
	if !ok {
		return nil
	}

	native := make([]dbdriver.Aggregation, len(aggs))
	for i := range aggs {
		native[i].Alias = aliases[i]
		if c := aggs[i].Count; c != nil {
			native[i].CountUpTo = (*int64)(c.UpTo)
		}
	}

	if err := v.ValidateAggregations(native); err != nil {
		return errFromDriver(err)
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
