package cloudasset

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/services/cloudasset/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// OperationsHandler serves the polls of export operations. It reads the
// records the provider keeps.
type OperationsHandler struct{ ops opdriver.Operations }

// NewOperations returns the Cloud Asset operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// Matches reports whether the handler serves r.
func (h *OperationsHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts /v1/{parent}/operations/cloudemu-export-{id}. Other services
// serve the other operations below a project.
func (*OperationsHandler) claims(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, apiPrefix) &&
		strings.Contains(r.URL.Path, "/operations/"+driver.ExportOperationPrefix)
}

// Routes declares the polls of the exports. In a project the route is more
// exact than Cloud SQL's operations, which serve the rest.
func (h *OperationsHandler) Routes() []server.Route {
	return sharedpath.Routes(serviceLabel, h.claims,
		apiPrefix+"{scopeType}/{scope}/operations/{operation}",
		apiPrefix+"projects/{project}/operations/{operation}",
	)
}

// ServeHTTP answers a poll with the recorded operation, or 404 for a name that
// has none.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required for operations.get")
		return
	}

	name := stripAPIPrefix(r.URL.Path)

	op, err := h.ops.GetOperation(r.Context(), name)
	if err == nil && op.Service != driver.OperationService {
		err = cerrors.Newf(cerrors.NotFound, "operation not found: %s", name)
	}

	if err != nil {
		writeCErr(w, err)
		return
	}

	var out driver.ExportResult
	if err := json.Unmarshal(op.Result, &out); err != nil {
		writeCErr(w, err)
		return
	}

	writeExportOperation(w, op, &out)
}
