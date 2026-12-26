// Package operations answers the poll URLs of Azure long-running operations
// from the records the providers keep: the status URL of
// Azure-AsyncOperation, and the result URL of Location. Every operation has
// finished before its first answer, so a poll is always terminal.
package operations

import (
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	statusSegment = "/operationstatuses/"
	resultSegment = "/operationresults/"

	resourcesNamespace = "Microsoft.Resources"
	typeMove           = "move"

	// minSegments is the shortest poll path:
	// /subscriptions/{sub}/operationresults/{id}.
	minSegments = 4
)

// pollTypes are the path segments before the id of an operation.
func pollTypes() []string {
	return []string{"operationstatuses", "operationresults", "asyncoperations", "azureasyncoperation", "whatifoperationresults"}
}

// Handler answers GETs of operation poll URLs.
type Handler struct {
	ops       opdriver.Operations // nil on a server wired without the provider's records
	renderers map[string]azurearm.ResultRenderer
}

// New returns the poll handler over ops. renderers maps the Service of a
// record to the codec of its result; a record without a result needs none.
// Without ops, a server wired by hand from single drivers, every poll reports
// success.
func New(ops opdriver.Operations, renderers map[string]azurearm.ResultRenderer) *Handler {
	return &Handler{ops: ops, renderers: renderers}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool { return h.claims(r) }

func (*Handler) claims(r *http.Request) bool { return IsPollPath(r.URL.Path) }

// Routes declares the poll paths of every resource provider.
func (h *Handler) Routes() []server.Route {
	return []server.Route{{Service: resourcesNamespace, Owns: h.claims}}
}

// IsPollPath reports whether urlPath is the poll URL of an operation.
func IsPollPath(urlPath string) bool {
	segs := strings.Split(strings.Trim(recordName(urlPath), "/"), "/")

	return len(segs) >= minSegments && segs[0] == "subscriptions" && slices.Contains(pollTypes(), segs[len(segs)-2])
}

// recordName is the name a poll path is recorded under: lower case, with repeated
// slashes collapsed as ARM ignores them. A client that joins an endpoint
// ending in "/" with the issued path polls "//subscriptions/...".
func recordName(urlPath string) string {
	name := strings.ToLower(strings.TrimRight(urlPath, "/"))
	for strings.Contains(name, "//") {
		name = strings.ReplaceAll(name, "//", "/")
	}

	return name
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErrFrom(w, errorTable(), cerrors.NewReason(cerrors.InvalidArgument, reasonMethodNotAllowed, "method not allowed"))
		return
	}

	name := recordName(r.URL.Path)

	if h.ops == nil {
		azurearm.WriteJSON(w, http.StatusOK, map[string]string{"name": path.Base(name), "status": "Succeeded"})
		return
	}

	op, result, err := h.lookup(r, name)
	if cerrors.IsNotFound(err) {
		azurearm.WriteCErrFrom(w, errorTable(), cerrors.Newf(cerrors.NotFound, "The async operation '%s' could not be found.", r.URL.Path))
		return
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if result {
		h.writeResult(w, op)
		return
	}

	h.writeStatus(w, op)
}

func (h *Handler) writeResult(w http.ResponseWriter, op *opdriver.Operation) {
	// Azure documents 204 for a finished move and for a finished validation.
	if op.Service == resourcesNamespace && op.Type == typeMove && op.Err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	azurearm.WriteOperationResult(w, op, h.renderers[op.Service])
}

func (h *Handler) writeStatus(w http.ResponseWriter, op *opdriver.Operation) {
	var details json.RawMessage

	if rd, ok := h.renderers[op.Service].(azurearm.DetailRenderer); ok && op.Err != nil {
		var err error
		if details, err = rd.RenderErrorDetails(op); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	azurearm.WriteOperationStatus(w, op, details)
}

// lookup returns the record of a poll URL and whether the URL asks for its
// result. A record is named by its status URL; the result URL of the same
// operation differs only in the segment before the id.
func (h *Handler) lookup(r *http.Request, name string) (op *opdriver.Operation, result bool, err error) {
	op, err = h.ops.GetOperation(r.Context(), name)
	if err == nil {
		return op, op.ResultPath == op.Name, nil
	}

	if !cerrors.IsNotFound(err) || !strings.Contains(name, resultSegment) {
		return nil, false, err
	}

	op, err = h.ops.GetOperation(r.Context(), strings.Replace(name, resultSegment, statusSegment, 1))

	return op, true, err
}
