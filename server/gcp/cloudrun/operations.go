package cloudrun

import (
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const actionWait = "wait"

// OperationsHandler serves the operations collection of a location: get, list,
// delete and :wait. It reads the records the provider keeps.
type OperationsHandler struct {
	ops   opdriver.Operations
	rules listRules
}

// listRules is the part of Cloud Run that says how operations.list reads its
// filter and page size.
type listRules interface {
	pageSizer
	OperationFilter(filter string) (*bool, error)
}

// NewOperations returns the Cloud Run operations handler over ops.
func NewOperations(ops opdriver.Operations, rules listRules) *OperationsHandler {
	return &OperationsHandler{ops: ops, rules: rules}
}

// claims accepts /v2/projects/{p}/locations/{l}/operations[/{op}[:wait]].
func (*OperationsHandler) claims(r *http.Request) bool {
	p, ok := parsePath(r.URL.Path)

	return ok && p.kind == operationsSeg
}

// Routes declares the v2 operations, shared with other services.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.LocationOperations().Choose(sharedpath.CloudRun, h.claims),
	})
}

// ServeHTTP answers one operations call. Every operation is done when its call
// returns, so wait answers like get. A name without a record is 404.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, _ := parsePath(r.URL.Path)
	if p.noMethod {
		writeNoMethod(w, r)
		return
	}

	switch {
	case p.name == "" && r.Method == http.MethodGet:
		h.list(w, r, &p)
	case p.name != "" && p.action == "" && r.Method == http.MethodGet,
		p.name != "" && p.action == actionWait && r.Method == http.MethodPost:
		h.get(w, r, &p)
	case p.name != "" && p.action == "" && r.Method == http.MethodDelete:
		h.delete(w, r, &p)
	case p.name != "" && p.action == actionCancel && r.Method == http.MethodPost:
		h.cancelNotFound(w, r, &p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *OperationsHandler) delete(w http.ResponseWriter, r *http.Request, p *crPath) {
	name := p.parent() + "/operations/" + p.name
	ctx := opdriver.WithMutationScope(r.Context(), opdriver.MutationScope{Owner: driver.OperationService})

	if err := h.ops.DeleteOperation(ctx, name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *OperationsHandler) cancelNotFound(w http.ResponseWriter, r *http.Request, p *crPath) {
	name := p.parent() + "/operations/" + p.name
	ctx := opdriver.WithMutationScope(r.Context(), opdriver.MutationScope{
		Owner:       driver.OperationService,
		Unsupported: []string{driver.OperationService},
	})

	if _, err := h.ops.CancelOperation(ctx, name); err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *OperationsHandler) get(w http.ResponseWriter, r *http.Request, p *crPath) {
	op, err := opdriver.ServiceOperation(r.Context(), h.ops, driver.OperationService, p.parent()+"/operations/"+p.name)
	if err != nil {
		writeErr(w, err)
		return
	}

	body, err := renderOperation(op)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, body)
}

func (h *OperationsHandler) list(w http.ResponseWriter, r *http.Request, p *crPath) {
	done, err := h.rules.OperationFilter(r.URL.Query().Get("filter"))
	if err != nil {
		writeErr(w, err)
		return
	}

	ops, err := h.ops.ListOperations(r.Context(), p.parent(), opdriver.Filter{Service: driver.OperationService})
	if err != nil {
		writeErr(w, err)
		return
	}

	all := make([]map[string]any, 0, len(ops))

	for i := range ops {
		body, err := renderOperation(&ops[i])
		if err != nil {
			writeErr(w, err)
			return
		}

		all = append(all, body)
	}

	if done != nil {
		all = slices.DeleteFunc(all, func(o map[string]any) bool { return o["done"] != *done })
	}

	items, next, err := pageConvert(h.rules, r, all, func(o *map[string]any) map[string]any { return *o })
	if err != nil {
		writeErr(w, err)
		return
	}

	out := map[string]any{"operations": items}

	if next != "" {
		out["nextPageToken"] = next
	}

	writeJSON(w, http.StatusOK, out)
}

func renderOperation(op *opdriver.Operation) (map[string]any, error) {
	response, metadata, err := OperationRenderer{}.RenderOperationResult(op)
	if err != nil {
		return nil, err
	}

	return gcprest.LongRunning(op, response, metadata), nil
}

// OperationRenderer renders the messages of a Cloud Run operation. Both are the
// resource the operation worked on.
type OperationRenderer struct{}

// MissingMethods keeps the shared location endpoint from bypassing v2 restrictions.
func (OperationRenderer) MissingMethods() lro.Missing { return lro.NoCancel }

// RenderOperationResult implements gcprest.ResultRenderer. The collection in
// the target's name says which driver type the record's Result is.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	p, ok := parsePath(pathPrefix + strings.TrimPrefix(op.Target, "projects/"))
	if !ok {
		return nil, nil, cerrors.Newf(cerrors.Internal, "operation %s: unknown target %q", op.Name, op.Target)
	}

	switch path.Base(path.Dir(op.Target)) {
	case jobsSeg:
		response, err = renderResult(op, &p, toJobResource, jobTypeURL)
	case executionsSeg:
		response, err = renderResult(op, &p, toExecutionResource, execTypeURL)
	case revisionsSeg:
		response, err = renderResult(op, &p, toRevisionResource, revisionTypeURL)
	default:
		response, err = renderResult(op, &p, toServiceResource, serviceTypeURL)
	}

	return response, response, err
}

func renderResult[D driver.Job | driver.Execution | driver.Revision | driver.Service, W any](
	op *opdriver.Operation, p *crPath, conv func(*D, *crPath) W, typeURL string,
) (json.RawMessage, error) {
	var res D
	if err := json.Unmarshal(op.Result, &res); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(conv(&res, p), typeURL)
}

// writeDoneOp answers a call that finished with its operation: the one the
// call recorded, or one without a name when it recorded none, such as a
// validate-only delete. res is the resource the operation carries.
func writeDoneOp(w http.ResponseWriter, r *http.Request, res any, typeURL string) {
	body, err := gcprest.TypedAny(res, typeURL)
	if err != nil {
		writeErr(w, err)
		return
	}

	op, _ := opdriver.SlotFrom(r.Context()).Operation()

	writeJSON(w, http.StatusOK, gcprest.LongRunning(&op, body, body))
}
