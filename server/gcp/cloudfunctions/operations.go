package cloudfunctions

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	v1OperationsPrefix = "/v1/operations/"

	gen1FunctionTypeURL  = "type.googleapis.com/google.cloud.functions.v1.CloudFunction"
	gen2FunctionTypeURL  = "type.googleapis.com/google.cloud.functions.v2.Function"
	gen2OperationTypeURL = "type.googleapis.com/google.cloud.functions.v2.OperationMetadata"
)

// OperationsHandler serves the polls of the operations of both generations. It
// reads the records the provider keeps.
type OperationsHandler struct {
	ops opdriver.Operations
}

// NewOperations returns the Cloud Functions operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// claims accepts /v1/operations/{op} and
// /v2/projects/{p}/locations/{l}/operations/{op} for an op with the v2 prefix.
// The other v2 operations are Cloud Run's.
func (*OperationsHandler) claims(r *http.Request) bool {
	_, ok := operationName(r.URL.Path)

	return ok
}

// Routes declares the operations of both generations, shared with other
// services.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.RootOperations().Choose(serviceLabel, h.claims),
		sharedpath.LocationOperations().Choose(serviceLabel, h.claims),
	})
}

// operationName is the name of the operation a poll path addresses.
func operationName(urlPath string) (string, bool) {
	urlPath = canonicalPath(urlPath)

	if strings.HasPrefix(urlPath, v1OperationsPrefix) {
		return strings.TrimPrefix(urlPath, "/v1/"), true
	}

	name, ok := strings.CutPrefix(urlPath, "/v2/")
	if !ok {
		return "", false
	}

	parent, id, ok := strings.Cut(name, "/"+operationsSeg+"/")
	parts := strings.Split(parent, "/")

	const parentParts = 4 // projects/{p}/locations/{l}

	return name, ok && len(parts) == parentParts && parts[0] == "projects" && parts[2] == locationsSeg &&
		strings.HasPrefix(id, sdrv.FunctionGen2OperationPrefix)
}

// ServeHTTP answers a poll with the recorded operation, or 404 for a name that
// has none. Cloud Functions v2 lacks operations.cancel and operations.delete,
// so those answer 404 Method not found. for a recorded operation.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, _ := operationName(r.URL.Path)

	if strings.HasPrefix(r.URL.Path, "/v2/") && (r.Method == http.MethodDelete ||
		(r.Method == http.MethodPost && strings.HasSuffix(name, ":cancel"))) {
		opName := strings.TrimSuffix(name, ":cancel")
		ctx := opdriver.WithMutationScope(r.Context(), opdriver.MutationScope{
			Owner:       sdrv.FunctionOperationService,
			Unsupported: []string{sdrv.FunctionOperationService},
		})

		var err error
		if r.Method == http.MethodDelete {
			err = h.ops.DeleteOperation(ctx, opName)
		} else {
			_, err = h.ops.CancelOperation(ctx, opName)
		}

		if err != nil {
			writeErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{})

		return
	}

	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	op, err := opdriver.ServiceOperation(r.Context(), h.ops, sdrv.FunctionOperationService, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	response, metadata, err := OperationRenderer{}.RenderOperationResult(op)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, gcprest.LongRunning(op, response, metadata))
}

// OperationRenderer renders the messages of a Cloud Functions operation.
type OperationRenderer struct{}

// MissingMethods keeps the shared location endpoint from bypassing v2 restrictions.
func (OperationRenderer) MissingMethods() lro.Missing { return lro.NoCancel | lro.NoDelete }

// RenderOperationResult implements gcprest.ResultRenderer. The response is the
// deployed function, or Empty after a delete.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	var detail sdrv.FunctionOperationDetail

	err = json.Unmarshal(op.Detail, &detail)
	if err != nil {
		return nil, nil, err
	}

	if metadata, err = operationMetadata(op, &detail); err != nil {
		return nil, nil, err
	}

	switch {
	case op.Result == nil:
		response = gcprest.EmptyAny()
	case detail.Generation == sdrv.FunctionGen2:
		response, err = gen2Response(op)
	default:
		response, err = gen1Response(op)
	}

	return response, metadata, err
}

func gen2Response(op *opdriver.Operation) (json.RawMessage, error) {
	var fn sdrv.Gen2Function
	if err := json.Unmarshal(op.Result, &fn); err != nil {
		return nil, err
	}

	return gcprest.TypedAny(gen2FunctionOf(&fn), gen2FunctionTypeURL)
}

func gen1Response(op *opdriver.Operation) (json.RawMessage, error) {
	var res sdrv.FunctionGen1Result
	if err := json.Unmarshal(op.Result, &res); err != nil {
		return nil, err
	}

	scope, ok := parseFunctionsPath("/v1/" + op.Target)
	if !ok {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: unreadable target", op.Name)
	}

	return gcprest.TypedAny(cloudFunctionOf(&res.Info, scope, &res.Metadata), gen1FunctionTypeURL)
}

// operationStage is one OperationMetadata.stages entry.
type operationStage struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// operationMetadata is the v2 OperationMetadata of op, with every stage
// complete. A v1 operation has none.
func operationMetadata(op *opdriver.Operation, detail *sdrv.FunctionOperationDetail) (json.RawMessage, error) {
	if detail.Generation != sdrv.FunctionGen2 {
		return nil, nil
	}

	stages := make([]operationStage, 0, len(detail.Stages))
	for _, n := range detail.Stages {
		stages = append(stages, operationStage{Name: n, State: "COMPLETE"})
	}

	return gcprest.TypedAny(map[string]any{
		"apiVersion":    "v2",
		"createTime":    op.Created.Format(time.RFC3339),
		"endTime":       op.Ended.Format(time.RFC3339),
		"target":        op.Target,
		"verb":          op.Type,
		"operationType": strings.ToUpper(op.Type) + "_FUNCTION",
		"stages":        stages,
	}, gen2OperationTypeURL)
}

// writeOp answers a finished call with the operation it recorded. A call
// without a slot (a handler served without server.Server) or a backend that
// keeps no records has none: the reply is then a done operation without a
// name. response is an Any, or the error of making it.
func writeOp(w http.ResponseWriter, r *http.Request, response json.RawMessage, err error) {
	op, recorded := opdriver.SlotFrom(r.Context()).Operation()

	var metadata json.RawMessage
	if err == nil && recorded {
		response, metadata, err = OperationRenderer{}.RenderOperationResult(&op)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, metadata))
}
