package memorystore

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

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

	dec := json.NewDecoder(bytes.NewReader(camelNames(body)))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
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

// camelNames renames the proto field names in body to their JSON names. The keys
// of the map fields are data and stay. A body that is not an object is returned
// as it is, for the decoder to report.
func camelNames(body []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return body
	}

	out, err := json.Marshal(renameKeys(root))
	if err != nil {
		return body
	}

	return out
}

func renameKeys(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))

		for key, value := range t {
			name := jsonFieldName(key)
			if name != "labels" && name != fieldRedisConfigs && name != "tags" {
				value = renameKeys(value)
			}

			out[name] = value
		}

		return out
	case []any:
		for i := range t {
			t[i] = renameKeys(t[i])
		}
	}

	return v
}
