package cloudlogging

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// OperationsHandler serves the operations of async log bucket calls.
type OperationsHandler struct {
	ops           opdriver.Operations
	sharedWithRun bool
}

// NewOperations returns a handler for the provider's log bucket records.
func NewOperations(ops opdriver.Operations, sharedWithRun bool) *OperationsHandler {
	return &OperationsHandler{ops: ops, sharedWithRun: sharedWithRun}
}

// Routes declares the shared project path and the other Logging parents.
func (h *OperationsHandler) Routes() []server.Route {
	routes := sharedpath.Routes(logdriver.BucketOperationService, h.claims,
		"/v2/organizations/{org}/locations/{location}/operations/**",
		"/v2/folders/{folder}/locations/{location}/operations/**",
		"/v2/billingAccounts/{account}/locations/{location}/operations/**",
	)

	project := sharedpath.LocationOperations().Choose(logdriver.BucketOperationService, h.claims)

	return server.WithCodec(gcprest.OnePlatform, append(routes, project))
}

// The operation ID identifies Logging on the shared v2 path. A regional
// project list without a service host defaults to Cloud Run, as before.
func (h *OperationsHandler) claims(r *http.Request) bool {
	const collectionParts = 5 // {kind}/{id}/locations/{location}/operations

	name, ok := strings.CutPrefix(r.URL.Path, basePrefix)
	if !ok {
		return false
	}

	parts := strings.Split(name, "/")
	shared := h.sharedWithRun && parts[0] == projectsSeg && r.Host != "logging.googleapis.com"

	switch len(parts) {
	case collectionParts:
		return !shared || parts[3] == "global"
	case collectionParts + 1:
		id, verb, _ := strings.Cut(parts[collectionParts], ":")
		if strings.HasPrefix(id, logdriver.BucketOperationPrefix) {
			return verb == "" || verb == "cancel"
		}

		return verb == "" && !shared
	default:
		return false
	}
}

// ServeHTTP handles operations.get, list and cancel.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, basePrefix)

	if target, cancel := strings.CutSuffix(name, ":cancel"); cancel {
		if !allow(w, r, http.MethodPost) {
			return
		}

		_, err := h.ops.CancelOperation(r.Context(), target)
		respondEmpty(w, err)

		return
	}

	if !allow(w, r, http.MethodGet) {
		return
	}

	if parent, list := strings.CutSuffix(name, "/operations"); list {
		h.list(w, r, parent)
		return
	}

	op, err := opdriver.ServiceOperation(r.Context(), h.ops, logdriver.BucketOperationService, name)
	if err != nil {
		writeErr(w, err)
		return
	}

	body, err := renderOperation(op)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, body)
}

func (h *OperationsHandler) list(w http.ResponseWriter, r *http.Request, parent string) {
	ops, err := h.ops.ListOperations(r.Context(), parent, opdriver.Filter{Service: logdriver.BucketOperationService})
	if err != nil {
		writeErr(w, err)
		return
	}

	items := make([]map[string]any, len(ops))
	for i := range ops {
		items[i], err = renderOperation(&ops[i])
		if err != nil {
			writeErr(w, err)
			return
		}
	}

	respondList(w, r, "operations", items, nil, func(item *map[string]any) map[string]any { return *item })
}

// OperationRenderer renders a saved log bucket without looking up its current state.
type OperationRenderer struct{}

// RenderOperationResult implements gcprest.ResultRenderer.
func (OperationRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	var b logdriver.LogBucket
	err = json.Unmarshal(op.Result, &b)

	if err != nil {
		return nil, nil, err
	}

	parent, _, _ := strings.Cut(op.Parent, "/locations/")

	return bucketMessages(op, parent, &b)
}

func bucketMessages(op *opdriver.Operation, parent string, b *logdriver.LogBucket) (response, metadata json.RawMessage, err error) {
	const prefix = "type.googleapis.com/google.logging.v2."

	response, err = gcprest.TypedAny(bucketConverter(parent)(b), prefix+"LogBucket")
	if err != nil {
		return nil, nil, err
	}

	state := "OPERATION_STATE_SUCCEEDED"
	if op.Canceled {
		// Google's enum ends in the same word as the shared driver's status.
		state = "OPERATION_STATE_" + logdriver.ExportTaskCancelled
	}

	metadata, err = gcprest.TypedAny(map[string]string{
		"state": state, "startTime": formatTime(op.Started), "endTime": formatTime(op.Ended),
	}, prefix+"BucketMetadata")

	return response, metadata, err
}

func renderOperation(op *opdriver.Operation) (map[string]any, error) {
	response, metadata, err := OperationRenderer{}.RenderOperationResult(op)
	if err != nil {
		return nil, err
	}

	return gcprest.LongRunning(op, response, metadata), nil
}

func writeBucketOperation(w http.ResponseWriter, r *http.Request, parent string, b *logdriver.LogBucket) {
	op, _ := opdriver.SlotFrom(r.Context()).Operation()

	response, metadata, err := bucketMessages(&op, parent, b)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&op, response, metadata))
}
