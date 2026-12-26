package opmeta

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// WriteRecorded answers a call that finished with its operation: the one the
// provider recorded, or one without a name and metadata when it recorded none,
// such as a delete of a resource that allowMissing lets be absent. response is
// the operation's Any, Empty for a delete, and metadata renders the
// OperationMetadata Any of the record.
func WriteRecorded(w http.ResponseWriter, r *http.Request, response json.RawMessage, metadata func(*opdriver.Operation) json.RawMessage) {
	op, recorded := opdriver.SlotFrom(r.Context()).Operation()
	if !recorded {
		gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, nil))
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, metadata(&op)))
}
