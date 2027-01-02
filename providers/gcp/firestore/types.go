package firestore

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	maxFieldNameBytes = 1500
	maxLatitude       = 90
	maxLongitude      = 180

	serverValueRequestTime = "REQUEST_TIME"
)

var reservedName = regexp.MustCompile(`^__.*__$`)

// checkItem refuses a document Firestore cannot store: an array directly inside
// an array, a reserved, empty or oversized field name, or a geo point off the
// globe.
func checkItem(item map[string]any) error {
	if err := checkArrays(item); err != nil {
		return err
	}

	return validateFields("", item)
}

// validateFields checks the fields of a document, or of a map value at the
// field path parent. The keys a document carries beside its fields hold a NUL
// byte, and match none of the rules.
func validateFields(parent string, fields map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(fields)) { // sorted so the error is stable
		vector := parent != "" && name == firestorevalue.VectorTypeKey && fields[name] == firestorevalue.VectorTypeName
		if !vector {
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

// validateTransform refuses a field transform Firestore cannot apply.
func validateTransform(t *driver.FirestoreTransform) error {
	for _, name := range t.Path {
		if err := validateFieldName("", name); err != nil {
			return err
		}
	}

	path := ""
	for _, name := range t.Path {
		path = joinFieldPath(path, name)
	}

	n := len(t.Also)
	if t.Op != 0 {
		n++
	}

	if n != 1 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The transform of field %q must set exactly one transform type, got %d.", path, n)
	}

	return validateOperand(path, t)
}

func validateOperand(path string, t *driver.FirestoreTransform) error {
	switch t.Op {
	case driver.FirestoreServerTime:
		if t.Operand != nil && t.Operand != serverValueRequestTime {
			return cerrors.Newf(cerrors.InvalidArgument, "The transform of field %q has an invalid setToServerValue %q; it must be %s.",
				path, t.Operand, serverValueRequestTime)
		}
	case driver.FirestoreIncrement:
		return checkNumber(path, "increment", t.Operand)
	case driver.FirestoreMaximum:
		return checkNumber(path, "maximum", t.Operand)
	case driver.FirestoreMinimum:
		return checkNumber(path, "minimum", t.Operand)
	case driver.FirestoreAppendMissing, driver.FirestoreRemoveAll:
		return validateValue(path, t.Elements)
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "The transform of field %q has an unknown type.", path)
	}

	return nil
}

func checkNumber(path, kind string, operand any) error {
	if _, _, _, ok := number(operand); !ok {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The %s transform of field %q must be an integer or a double value.", kind, path)
	}

	return nil
}
