package bastion

import (
	"math"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Inclusive scaleUnits bounds accepted for an explicit value.
const (
	minScaleUnits = 2
	maxScaleUnits = 50
)

// Small generic-JSON extraction helpers shared by the bastion operations. All
// are defensive: a missing or wrongly-typed field yields the zero value rather
// than panicking, so a malformed request body never 500s.

// skuName reads the top-level sku.name, or "".
func skuName(sku *skuJSON) string {
	if sku == nil {
		return ""
	}

	return sku.Name
}

// scaleUnitsFromProps reads properties.scaleUnits (a JSON number decodes to
// float64). An absent field yields 0 so the store applies the default; an
// explicit value that is not an integer in the allowed range is rejected rather
// than truncated or silently defaulted.
func scaleUnitsFromProps(props map[string]any) (int, error) {
	raw, present := props[scaleUnitsKey]
	if !present || raw == nil {
		return 0, nil
	}

	v, ok := raw.(float64)
	if !ok || v != math.Trunc(v) || v < minScaleUnits || v > maxScaleUnits {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"scaleUnits must be an integer between %d and %d.", minScaleUnits, maxScaleUnits)
	}

	return int(v), nil
}

// boolField reads m[key] as a *bool: the pointer target when present, or nil so
// an unset flag stays distinguishable from an explicit false.
func boolField(m map[string]any, key string) *bool {
	v, ok := m[key].(bool)
	if !ok {
		return nil
	}

	return &v
}

// boolOrFalse projects a *bool as an always-present boolean (nil → false),
// matching Azure, which returns every feature toggle as an explicit boolean.
func boolOrFalse(p *bool) bool {
	return p != nil && *p
}

// nestedID reads m[key].id when m[key] is a JSON object.
func nestedID(m map[string]any, key string) string {
	obj, ok := m[key].(map[string]any)
	if !ok {
		return ""
	}

	return stringField(obj, "id")
}

// stringField reads m[key] as a string, or "".
func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)

	return s
}

// stripKeys returns a copy of props with the given keys removed, or nil when the
// result is empty. The modeled keys and read-only inputs a client echoed back are
// dropped so they never double up on read.
func stripKeys(props map[string]any, keys []string) map[string]any {
	if len(props) == 0 {
		return nil
	}

	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}

	out := make(map[string]any, len(props))

	for k, v := range props {
		if _, skip := drop[k]; skip {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// optionalSubResource wraps a non-empty id in a subResource, or returns nil.
func optionalSubResource(id string) *subResource {
	if id == "" {
		return nil
	}

	return &subResource{ID: id}
}

// firstNonEmpty returns a if non-empty, otherwise b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
