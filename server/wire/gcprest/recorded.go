package gcprest

import (
	"encoding/json"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// emptyTypeURL is the Any type URL of a delete operation's response.
const emptyTypeURL = "type.googleapis.com/google.protobuf.Empty"

// EmptyAny returns the google.protobuf.Empty Any a completed delete carries.
func EmptyAny() json.RawMessage {
	return json.RawMessage(`{"@type":"` + emptyTypeURL + `"}`)
}

// operationMetadata is the common shape of the per-service OperationMetadata
// messages (alloydb.v1, eventarc.v1 and the google.cloud.common one Filestore
// uses all declare these fields).
type operationMetadata struct {
	CreateTime string `json:"createTime,omitempty"`
	EndTime    string `json:"endTime,omitempty"`
	Target     string `json:"target,omitempty"`
	Verb       string `json:"verb,omitempty"`
	APIVersion string `json:"apiVersion,omitempty"`
}

// OperationMetadata returns an OperationMetadata Any of the given type URL for
// an operation of a v1 API on target that started and finished at now, or nil
// when now is zero.
func OperationMetadata(typeURL string, now time.Time, target, verb string) json.RawMessage {
	return VersionedOperationMetadata(typeURL, "v1", now, target, verb)
}

// VersionedOperationMetadata is OperationMetadata for an operation started
// through apiVersion.
func VersionedOperationMetadata(typeURL, apiVersion string, now time.Time, target, verb string) json.RawMessage {
	if now.IsZero() {
		return nil
	}

	ts := FormatTime(now)

	return AnyOrNil(operationMetadata{CreateTime: ts, EndTime: ts, Target: target, Verb: verb, APIVersion: apiVersion}, typeURL)
}

// AnyOrNil is TypedAny, with nil for a v that is no JSON object.
func AnyOrNil(v any, typeURL string) json.RawMessage {
	raw, err := TypedAny(v, typeURL)
	if err != nil {
		return nil
	}

	return raw
}

// WriteRecorded answers a call that finished with its operation: the one the
// provider recorded, or one without a name and metadata when it recorded none,
// such as a delete of a resource that allowMissing lets be absent. response is
// the operation's Any, EmptyAny for a delete, and metadata renders the
// OperationMetadata Any of the record.
func WriteRecorded(w http.ResponseWriter, r *http.Request, response json.RawMessage, metadata func(*opdriver.Operation) json.RawMessage) {
	op, recorded := opdriver.SlotFrom(r.Context()).Operation()
	if !recorded {
		WriteJSON(w, http.StatusOK, LongRunning(&op, response, nil))
		return
	}

	WriteJSON(w, http.StatusOK, LongRunning(&op, response, metadata(&op)))
}

// WriteOperationMethodNotFound answers a method absent from a service's API.
func WriteOperationMethodNotFound(w http.ResponseWriter) {
	WriteCErr(w, cerrors.New(cerrors.NotFound, "Method not found."))
}
