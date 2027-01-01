package bastion

import "encoding/json"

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

// decodeScaleUnits decodes properties.scaleUnits as an optional JSON int32.
// Absent or null yields (0, false, nil) so the provider applies the default;
// an explicit integer yields (value, true, nil) so the provider enforces the
// allowed range (including rejecting an explicit 0). Fractional or non-numeric
// values fail JSON decoding.
func decodeScaleUnits(raw map[string]json.RawMessage) (units int, set bool, err error) {
	v, ok := raw[scaleUnitsKey]
	if !ok {
		return 0, false, nil
	}

	var p *int32
	if uerr := json.Unmarshal(v, &p); uerr != nil {
		return 0, false, uerr
	}

	if p == nil {
		return 0, false, nil
	}

	return int(*p), true, nil
}

// decodeProps decodes each entry of raw into generic JSON values for the
// modeled helpers and OtherProps echo.
func decodeProps(raw map[string]json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	out := make(map[string]any, len(raw))

	for k, v := range raw {
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			return nil, err
		}

		out[k] = val
	}

	return out, nil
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
