// Package athena implements the AWS Athena JSON 1.1 protocol as a
// server.Handler. Point the real aws-sdk-go-v2/service/athena client (or the
// `aws athena` CLI, or the Terraform AWS provider) at a Server registered with
// this handler and workgroup, named-query, query-execution, and Data Catalog
// operations run against an in-memory Athena driver.
//
// Athena uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "AmazonAthena.").
package athena

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	athenadriver "github.com/stackshy/cloudemu/v2/services/athena/driver"
)

const targetPrefix = "AmazonAthena."

// Handler serves Athena JSON-RPC requests against an Athena driver.
type Handler struct {
	athena athenadriver.Athena
	routes map[string]http.HandlerFunc
}

// New returns an Athena handler backed by d.
func New(d athenadriver.Athena) *Handler {
	h := &Handler{athena: d}
	h.routes = map[string]http.HandlerFunc{
		"CreateWorkGroup":    h.createWorkGroup,
		"GetWorkGroup":       h.getWorkGroup,
		"UpdateWorkGroup":    h.updateWorkGroup,
		"DeleteWorkGroup":    h.deleteWorkGroup,
		"ListWorkGroups":     h.listWorkGroups,
		"CreateNamedQuery":   h.createNamedQuery,
		"GetNamedQuery":      h.getNamedQuery,
		"DeleteNamedQuery":   h.deleteNamedQuery,
		"ListNamedQueries":   h.listNamedQueries,
		"UpdateNamedQuery":   h.updateNamedQuery,
		"BatchGetNamedQuery": h.batchGetNamedQuery,

		"CreatePreparedStatement":   h.createPreparedStatement,
		"GetPreparedStatement":      h.getPreparedStatement,
		"UpdatePreparedStatement":   h.updatePreparedStatement,
		"DeletePreparedStatement":   h.deletePreparedStatement,
		"ListPreparedStatements":    h.listPreparedStatements,
		"BatchGetPreparedStatement": h.batchGetPreparedStatement,
		"BatchGetQueryExecution":    h.batchGetQueryExecution,

		"StartQueryExecution": h.startQueryExecution,
		"GetQueryExecution":   h.getQueryExecution,
		"GetQueryResults":     h.getQueryResults,
		"StopQueryExecution":  h.stopQueryExecution,
		"ListQueryExecutions": h.listQueryExecutions,

		"GetQueryRuntimeStatistics": h.getQueryRuntimeStatistics,
		"ListEngineVersions":        h.listEngineVersions,
		"ListExecutors":             h.listExecutors,

		"GetDatabase":         h.getDatabase,
		"ListDatabases":       h.listDatabases,
		"GetTableMetadata":    h.getTableMetadata,
		"ListTableMetadata":   h.listTableMetadata,
		"CreateDataCatalog":   h.createDataCatalog,
		"GetDataCatalog":      h.getDataCatalog,
		"ListDataCatalogs":    h.listDataCatalogs,
		"UpdateDataCatalog":   h.updateDataCatalog,
		"DeleteDataCatalog":   h.deleteDataCatalog,
		"TagResource":         h.tagResource,
		"UntagResource":       h.untagResource,
		"ListTagsForResource": h.listTagsForResource,
	}

	return h
}

// Matches returns true for Athena-shaped requests (X-Amz-Target of
// "AmazonAthena.<Operation>").
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "athena"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches Athena operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported Athena operation: "+r.Header.Get("X-Amz-Target"))
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error).
func dispatch[Req any](
	h *Handler, w http.ResponseWriter, r *http.Request,
	call func(*Handler, context.Context, *Req) (any, error),
) {
	var req Req
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	out, err := call(h, r.Context(), &req)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// writeErr maps a driver error to the closest Athena JSON error type. Errors
// tagged with a specific Athena exception (via driver.APIError) take precedence
// so InvalidRequestException / ResourceNotFoundException surface as themselves.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	var apiErr *athenadriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, http.StatusBadRequest, apiErr.Exception, msg)

		return
	}

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, athenadriver.ExResourceNotFound, msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, athenadriver.ExInvalidRequest, msg)
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		awsjson.WriteError(w, http.StatusBadRequest, athenadriver.ExTooManyRequests, msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, athenadriver.ExInternalServer, msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
