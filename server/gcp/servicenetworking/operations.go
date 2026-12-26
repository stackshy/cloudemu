package servicenetworking

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

const (
	apiPrefix = "/v1/"

	// connectionTypeURL is the Any type of a create or patch operation's response.
	connectionTypeURL = "type.googleapis.com/google.cloud.servicenetworking.v1.Connection"
)

// OperationsHandler serves the polls of Service Networking operations. It
// reads the records the provider keeps.
type OperationsHandler struct{ ops opdriver.Operations }

// NewOperations returns the Service Networking operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// Matches reports whether the handler serves r.
func (h *OperationsHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts GET /v1/operations/sn-{id}.
func (*OperationsHandler) claims(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, apiPrefix+driver.OperationPrefix)
}

// Routes declares the operations, shared with other services.
func (h *OperationsHandler) Routes() []server.Route {
	return []server.Route{
		sharedpath.RootOperations().Choose(serviceLabel, h.claims),
	}
}

// ServeHTTP answers a poll with the recorded operation, or 404 for a name that
// has none.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, apiPrefix)

	op, err := h.ops.GetOperation(r.Context(), name)
	if err == nil && op.Service != driver.OperationService {
		err = cerrors.Newf(cerrors.NotFound, "operation %s not found", name)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	response, err := operationResponse(op)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, gcprest.LongRunning(op, response, nil))
}

// operationResponse is the connection the operation wrote, or Empty after a
// delete.
func operationResponse(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Result == nil {
		return opmeta.Empty(), nil
	}

	var conn driver.Connection
	if err := json.Unmarshal(op.Result, &conn); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(conn, connectionTypeURL)
}

// writeOp answers a finished call with the operation it recorded, or with one
// that has no name when the backend keeps no records. err is the call's error
// or that of making response.
func writeOp(w http.ResponseWriter, r *http.Request, response json.RawMessage, err error) {
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op, _ := opdriver.SlotFrom(r.Context()).Operation()

	writeJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, nil))
}
