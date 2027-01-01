// archguard:path server/gcp/thing/handler.go
package thing

import "encoding/json"

const (
	specTag = "cloudemu:spec"
	nameTag = "cloudemu:name"
	annSpec = "run.googleapis.com/spec"
)

type spec struct{ Name string }

func encodeJSON(v any) string {
	b, _ := json.Marshal(v)

	return string(b)
}

func marshalSpec(s spec) string { return encodeJSON(s) }

func bad(tags map[string]string, s spec, update func(map[string]string)) {
	if b, err := json.Marshal(s); err == nil {
		tags[specTag] = string(b) // want
	}

	if text := marshalSpec(s); text != "" {
		tags[specTag] = text // want
	}

	update(map[string]string{specTag: encodeJSON(s)}) // want
}

func good(tags map[string]string, s spec, raw string) map[string]json.RawMessage {
	tags[nameTag] = s.Name
	tags[nameTag] = string([]byte(raw))
	b, _ := json.Marshal(s)
	tags[annSpec] = string(b)

	return map[string]json.RawMessage{"spec": b}
}
