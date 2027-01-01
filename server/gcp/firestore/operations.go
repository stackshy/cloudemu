package firestore

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Types of the messages an admin operation carries.
const (
	adminTypePrefix = "type.googleapis.com/google.firestore.admin.v1."
	typeDatabase    = adminTypePrefix + "Database"
	typeIndex       = adminTypePrefix + "Index"
	typeField       = adminTypePrefix + "Field"

	segOperations   = "operations"
	stateSuccessful = "SUCCESSFUL"
)

// OperationsHandler serves GET and DELETE of
// /v1/projects/{p}/databases/{db}/operations/{op} from the records the
// provider keeps.
type OperationsHandler struct {
	ops opdriver.Operations
}

// NewOperations returns the Firestore operations handler over ops. Register it
// before the document handler, which claims every /v1/projects/ path.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// claims accepts the operation paths of a database.
func (*OperationsHandler) claims(r *http.Request) bool {
	if _, ok := operationsParent(r.URL.Path); ok {
		return true
	}

	_, ok := operationName(r.URL.Path)

	return ok
}

// Routes declares the operations of a database.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, sharedpath.Routes(serviceLabel, h.claims,
		databasesTemplate+"/{database}/"+segOperations,
		databasesTemplate+"/{database}/"+segOperations+"/{operation}",
	))
}

// operationName is the name of the operation a poll path addresses.
func operationName(urlPath string) (string, bool) {
	name, ok := strings.CutPrefix(urlPath, "/v1/")
	parts := strings.Split(name, "/")

	const nameParts = 6 // projects/{p}/databases/{db}/operations/{op}

	return name, ok && len(parts) == nameParts &&
		parts[0] == segProjects && parts[2] == segDatabases && parts[4] == segOperations && !strings.Contains(parts[5], ":")
}

// operationsParent is the database whose operations a list path asks for.
func operationsParent(urlPath string) (string, bool) {
	name, ok := strings.CutPrefix(urlPath, "/v1/")
	parts := strings.Split(name, "/")

	const listParts = 5 // projects/{p}/databases/{db}/operations

	ok = ok && len(parts) == listParts && parts[0] == segProjects && parts[2] == segDatabases && parts[4] == segOperations

	return strings.TrimSuffix(name, "/"+segOperations), ok
}

// list answers GET .../databases/{db}/operations.
func (h *OperationsHandler) list(w http.ResponseWriter, r *http.Request, parent string) {
	q := r.URL.Query()

	// returnPartialSuccess is for reads across collections, which this is not.
	if partial, _ := strconv.ParseBool(q.Get("returnPartialSuccess")); partial {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "returnPartialSuccess is not supported"))
		return
	}

	// Without a filter Firestore lists what is running or failed; a filter such
	// as done:true selects from every operation.
	ops, err := h.ops.ListOperations(r.Context(), parent, opdriver.Filter{
		Service: dbdriver.FirestoreOperationService, OmitSucceeded: q.Get("filter") == "",
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(ops))

	for i := range ops {
		response, metadata, err := OperationRenderer{}.RenderOperationResult(&ops[i])
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		out = append(out, gcprest.LongRunning(&ops[i], response, metadata))
	}

	writeFilteredList(w, r, segOperations, out, keyName, "done", "metadata", "response", "error")
}

// ServeHTTP answers a list, a poll or a delete, with 404 for an operation that has no
// record.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parent, isList := operationsParent(r.URL.Path)
	if isList && r.Method == http.MethodGet {
		h.list(w, r, parent)
		return
	}

	if isList || (r.Method != http.MethodGet && r.Method != http.MethodDelete) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	name, _ := operationName(r.URL.Path)

	op, err := h.ops.GetOperation(r.Context(), name)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "operation %s not found", name))
		return
	}

	if r.Method == http.MethodDelete {
		err = h.ops.DeleteOperation(r.Context(), name)
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, map[string]any{})

		return
	}

	response, metadata, err := OperationRenderer{}.RenderOperationResult(op)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(op, response, metadata))
}

// OperationRenderer renders the messages of a Firestore admin operation.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	switch op.Type {
	case dbdriver.FirestoreCreateIndex:
		// The server picks the index id: Terraform reads the name from here.
		metadata, err = gcprest.TypedAny(
			map[string]any{"index": op.Target, keyState: indexStateReady}, adminTypePrefix+"IndexOperationMetadata")
		if err == nil {
			response, err = renderResult(op.Result, renderIndex, typeIndex)
		}
	case dbdriver.FirestoreUpdateField:
		metadata, err = gcprest.TypedAny(map[string]any{"field": op.Target}, adminTypePrefix+"FieldOperationMetadata")
		if err == nil {
			response, err = renderResult(op.Result, renderField, typeField)
		}
	case dbdriver.FirestoreExportDocuments, dbdriver.FirestoreImportDocuments:
		return renderTransfer(op)
	default:
		response, err = renderResult(op.Result, renderDatabase, typeDatabase)
	}

	return response, metadata, err
}

// renderResult renders the driver value in raw as an Any of the given type.
func renderResult[T any](raw json.RawMessage, render func(*T) map[string]any, typeURL string) (json.RawMessage, error) {
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(render(&v), typeURL)
}

func renderTransfer(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	var t dbdriver.FirestoreTransfer

	err = json.Unmarshal(op.Detail, &t)
	if err != nil {
		return nil, nil, err
	}

	kind, uriField := "ExportDocumentsMetadata", keyOutputURI
	if t.Import {
		kind, uriField = "ImportDocumentsMetadata", "inputUriPrefix"
	}

	fields := map[string]any{
		uriField:         t.URI,
		"operationState": stateSuccessful,
		"startTime":      op.Started.UTC().Format(time.RFC3339Nano),
		"endTime":        op.Ended.UTC().Format(time.RFC3339Nano),
	}
	if len(t.CollectionIDs) > 0 {
		fields["collectionIds"] = t.CollectionIDs
	}

	metadata, err = gcprest.TypedAny(fields, adminTypePrefix+kind)
	if err != nil {
		return nil, nil, err
	}

	body, typeURL := transferResponse(&t)
	response, err = gcprest.TypedAny(body, typeURL)

	return response, metadata, err
}

// transferResponse is the response message of an export or import and its type.
func transferResponse(t *dbdriver.FirestoreTransfer) (body map[string]any, typeURL string) {
	if t.Import {
		return map[string]any{}, "type.googleapis.com/google.protobuf.Empty"
	}

	return map[string]any{keyOutputURI: t.URI}, adminTypePrefix + "ExportDocumentsResponse"
}

// writeOperation answers a finished call with the operation it recorded. A
// backend that keeps no records has none: the reply is then a done operation
// without a name whose response is body, of the given type.
func writeOperation(w http.ResponseWriter, r *http.Request, body map[string]any, typeURL string) {
	op, recorded := opdriver.SlotFrom(r.Context()).Operation()

	var (
		response, metadata json.RawMessage
		err                error
	)

	if recorded {
		response, metadata, err = OperationRenderer{}.RenderOperationResult(&op)
	} else {
		response, err = gcprest.TypedAny(body, typeURL)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, metadata))
}
