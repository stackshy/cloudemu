package memorystore

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

var errDuplicateField = errors.New("json: a field is given under both of its names")

// ignoredFields are the fields of redis/v1 Instance that cloudemu takes in a
// request and does not use.
type ignoredFields struct {
	StatusMessage                json.RawMessage `json:"statusMessage,omitempty"`
	MaintenanceSchedule          json.RawMessage `json:"maintenanceSchedule,omitempty"`
	SuspensionReasons            json.RawMessage `json:"suspensionReasons,omitempty"`
	AvailableMaintenanceVersions json.RawMessage `json:"availableMaintenanceVersions,omitempty"`
	SatisfiesPzs                 json.RawMessage `json:"satisfiesPzs,omitempty"`
	SatisfiesPzi                 json.RawMessage `json:"satisfiesPzi,omitempty"`
	Tags                         json.RawMessage `json:"tags,omitempty"`
}

// decodeInstance reads an Instance body. As in protobuf JSON, a field may be
// named in lowerCamelCase or as in the proto, and a name the message lacks is
// refused. It writes the error response itself.
func decodeInstance(w http.ResponseWriter, r *http.Request, v *instanceJSON) bool {
	body, ok := gcpenum.ReadBody(w, r, instanceEnums)
	if !ok {
		return false
	}

	var req struct {
		instanceJSON
		ignoredFields
	}

	if err := decodeStrict(body, &req); err != nil {
		msg := err.Error()
		if name, unknown := strings.CutPrefix(msg, "json: unknown field "); unknown {
			msg = "Invalid JSON payload received. Unknown name " + name + ": Cannot find field."
		}

		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, msg))

		return false
	}

	*v = req.instanceJSON

	return true
}

// decodeStrict decodes body into v. It refuses an unknown field and a field that
// is given under both of its names.
func decodeStrict(body []byte, v any) error {
	body, ok := camelNames(body)
	if !ok {
		return errDuplicateField
	}

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()

	return dec.Decode(v)
}

// camelNames rejects duplicate aliases and leaves malformed input to the decoder.
func camelNames(body []byte) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return body, true
	}

	normalized, ok := renameKeys(root)
	if !ok {
		return nil, false
	}

	out, err := json.Marshal(normalized)
	if err != nil {
		return body, true
	}

	return out, true
}

func isMapField(name string) bool {
	return name == "labels" || name == fieldRedisConfigs || name == "tags"
}

func renameKeys(v any) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))

		for key, value := range t {
			name := jsonFieldName(key)
			if _, exists := out[name]; exists {
				return nil, false
			}

			// Map keys are user data.
			if !isMapField(name) {
				var ok bool
				if value, ok = renameKeys(value); !ok {
					return nil, false
				}
			}

			out[name] = value
		}

		return out, true
	case []any:
		for i := range t {
			var ok bool
			if t[i], ok = renameKeys(t[i]); !ok {
				return nil, false
			}
		}
	}

	return v, true
}
