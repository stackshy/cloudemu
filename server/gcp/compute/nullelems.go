package compute

import (
	"bytes"
	"encoding/json"
)

// dropNullElements removes null entries from every array in raw, as the API
// does. The Terraform provider sends nodeAffinities as [null] when there are
// none and crashes reading that back. raw is returned unchanged when it does
// not parse.
func dropNullElements(raw json.RawMessage) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if dec.Decode(&v) != nil {
		return raw
	}

	out, err := json.Marshal(withoutNulls(v))
	if err != nil {
		return raw
	}

	return out
}

func withoutNulls(v any) any {
	switch t := v.(type) {
	case []any:
		kept := make([]any, 0, len(t))

		for _, e := range t {
			if e != nil {
				kept = append(kept, withoutNulls(e))
			}
		}

		return kept
	case map[string]any:
		for k, e := range t {
			t[k] = withoutNulls(e)
		}
	}

	return v
}
