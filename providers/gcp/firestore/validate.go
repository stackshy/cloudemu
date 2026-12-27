package firestore

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	maxResourceIDBytes = 1500
	maxFieldNameBytes  = 1500
	maxLatitude        = 90
	maxLongitude       = 180

	// A map holding vectorTypeKey with the value vectorTypeName is a vector, the
	// one use of a reserved field name a client may store.
	vectorTypeKey  = "__type__"
	vectorTypeName = "__vector__"

	serverValueRequestTime = "REQUEST_TIME"
)

// Field transform kinds, named as in the Firestore API.
const (
	transformServerValue = "setToServerValue"
	transformIncrement   = "increment"
	transformMaximum     = "maximum"
	transformMinimum     = "minimum"
	transformArrayUnion  = "appendMissingElements"
	transformArrayRemove = "removeAllFromArray"
)

var (
	reservedName = regexp.MustCompile(`^__.*__$`)    // a resource id or a field name
	datastoreID  = regexp.MustCompile(`^__id\d+__$`) // the reserved form a numeric Datastore id takes
)

// Compile-time check that Mock implements driver.DocumentValidator.
var _ driver.DocumentValidator = (*Mock)(nil)

// ValidateResourceID rejects a collection or document id that is a relative
// path, contains a slash, is too long or is reserved.
func (*Mock) ValidateResourceID(id string) error {
	switch {
	case id == "." || id == "..":
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid.", id)
	case len(id) > maxResourceIDBytes:
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id is longer than %d bytes.", maxResourceIDBytes)
	case strings.Contains(id, "/"):
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid because it contains a forward slash (/).", id)
	case reservedName.MatchString(id) && !datastoreID.MatchString(id):
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid because it is reserved.", id)
	default:
		return nil
	}
}

// ValidateDocument rejects reserved, empty and oversized field names and geo
// points off the globe, at any depth.
func (*Mock) ValidateDocument(fields map[string]any) error {
	return validateFields("", fields)
}

// ValidateFieldTransforms rejects the field transforms Firestore refuses.
func (*Mock) ValidateFieldTransforms(transforms []driver.FieldTransform) error {
	for i := range transforms {
		if err := validateTransform(&transforms[i]); err != nil {
			return err
		}
	}

	return nil
}

// ValidateAggregations rejects a count bound that is not positive and an alias
// used twice.
func (*Mock) ValidateAggregations(aggregations []driver.Aggregation) error {
	seen := make(map[string]bool, len(aggregations))

	for i, a := range aggregations {
		if a.CountUpTo != nil && *a.CountUpTo <= 0 {
			return cerrors.Newf(cerrors.InvalidArgument,
				"aggregations[%d].count.upTo must be greater than zero, got %d", i, *a.CountUpTo)
		}

		if seen[a.Alias] {
			return cerrors.Newf(cerrors.InvalidArgument,
				"aggregations[%d]: alias %q is not unique across all aggregation aliases", i, a.Alias)
		}

		seen[a.Alias] = true
	}

	return nil
}

func validateTransform(ft *driver.FieldTransform) error {
	for _, name := range ft.Segments {
		if err := validateFieldName("", name); err != nil {
			return err
		}
	}

	if n := len(ft.Ops); n != 1 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The transform of field %q must set exactly one transform type, got %d.", ft.Path, n)
	}

	op := ft.Ops[0]

	switch op.Kind {
	case transformServerValue:
		if op.Operand != serverValueRequestTime {
			return cerrors.Newf(cerrors.InvalidArgument, "The transform of field %q has an invalid setToServerValue %q; it must be %s.",
				ft.Path, op.Operand, serverValueRequestTime)
		}
	case transformIncrement, transformMaximum, transformMinimum:
		if !isNumber(op.Operand) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The %s transform of field %q must be an integer or a double value.", op.Kind, ft.Path)
		}
	case transformArrayUnion, transformArrayRemove:
		return validateValue(ft.Path, op.Operand)
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "The transform of field %q has an unknown type %q.", ft.Path, op.Kind)
	}

	return nil
}

func isNumber(v any) bool {
	switch v.(type) {
	case int64, float64:
		return true
	default:
		return false
	}
}

// validateFields checks the fields of a document, or of a map value at the
// field path parent.
func validateFields(parent string, fields map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(fields)) { // sorted so the error is stable
		if !isVectorType(parent, name, fields[name]) {
			if err := validateFieldName(parent, name); err != nil {
				return err
			}
		}

		if err := validateValue(joinFieldPath(parent, name), fields[name]); err != nil {
			return err
		}
	}

	return nil
}

// validateFieldName applies the field name rules. parent is the path of the map
// holding the field, empty for a top-level field.
func validateFieldName(parent, name string) error {
	in := ""
	if parent != "" {
		in = fmt.Sprintf(" in %q", parent)
	}

	switch {
	case name == "":
		return cerrors.Newf(cerrors.InvalidArgument, "Field name%s cannot be empty.", in)
	case len(name) > maxFieldNameBytes:
		return cerrors.Newf(cerrors.InvalidArgument, "Field name%s is longer than %d bytes.", in, maxFieldNameBytes)
	case reservedName.MatchString(name):
		return cerrors.Newf(cerrors.InvalidArgument, "Field name %q%s is invalid because it is reserved.", name, in)
	default:
		return nil
	}
}

// isVectorType reports whether a field is the type marker of a vector, which is
// always a map value and never the document itself.
func isVectorType(parent, name string, v any) bool {
	return parent != "" && name == vectorTypeKey && v == vectorTypeName
}

// validateValue checks the value of the field at path and everything nested in
// it.
func validateValue(path string, v any) error {
	switch v := v.(type) {
	case *firestorevalue.GeoPoint:
		return validateGeoPoint(path, *v)
	case firestorevalue.GeoPoint:
		return validateGeoPoint(path, v)
	case map[string]any:
		return validateFields(path, v)
	case []any:
		for i := range v {
			if err := validateValue(fmt.Sprintf("%s[%d]", path, i), v[i]); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateGeoPoint(path string, g firestorevalue.GeoPoint) error {
	switch {
	case math.Abs(g.Latitude) > maxLatitude:
		return cerrors.Newf(cerrors.InvalidArgument, "Field %q has latitude %v, which is not between -%d and %d.",
			path, g.Latitude, maxLatitude, maxLatitude)
	case math.Abs(g.Longitude) > maxLongitude:
		return cerrors.Newf(cerrors.InvalidArgument, "Field %q has longitude %v, which is not between -%d and %d.",
			path, g.Longitude, maxLongitude, maxLongitude)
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
