package azurearm

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// operationLocationHeader is the poll URL header of the services that follow
// the Azure REST guidelines instead of ARM's own.
const operationLocationHeader = "Operation-Location"

// The terminal states of an ARM operation.
const (
	statusSucceeded = "Succeeded"
	statusFailed    = "Failed"
	statusCanceled  = "Canceled"
)

// ResultRenderer renders the result of a service's operation, from the Result
// of its record.
type ResultRenderer interface {
	// RenderOperationResult returns the JSON body the result URL answers, nil
	// when the operation has none.
	RenderOperationResult(op *opdriver.Operation) (json.RawMessage, error)
}

// AcceptAsync points the client at the operation that r's driver call
// started: Azure-AsyncOperation (Operation-Location for a KindARMOpLocation
// record) and, when the record has a result URL, Location. The URLs keep the
// api-version of r. The caller writes the status and body; a call that
// started no operation leaves the headers alone, a synchronous reply.
func AcceptAsync(w http.ResponseWriter, r *http.Request) {
	op, ok := opdriver.SlotFrom(r.Context()).Operation()
	if !ok {
		return
	}

	pollURL := func(p string) string {
		u := url.URL{Scheme: requestScheme(r), Host: r.Host, Path: p}
		if v := r.URL.Query().Get("api-version"); v != "" {
			u.RawQuery = url.Values{"api-version": {v}}.Encode()
		}

		return u.String()
	}

	header := asyncOperationHeader
	if op.Kind == opdriver.KindARMOpLocation {
		header = operationLocationHeader
	}

	if op.ResultPath != op.Name {
		// Assigned directly to keep ARM's spelling of the header.
		w.Header()[header] = []string{pollURL(op.Name)}
	}

	if op.ResultPath != "" {
		w.Header().Set("Location", pollURL(op.ResultPath))
	}

	w.Header().Set(retryAfterHeader, "0")
}

// operationStatus is the body of an operation status poll.
type operationStatus struct {
	EndTime   string     `json:"endTime"`
	Error     *errorBody `json:"error,omitempty"`
	Name      string     `json:"name"`
	StartTime string     `json:"startTime"`
	Status    string     `json:"status"`
}

// WriteOperationStatus answers a poll of op's status URL. The poll itself
// succeeds whatever became of the operation, so the reply is always 200.
func WriteOperationStatus(w http.ResponseWriter, op *opdriver.Operation) {
	body := operationStatus{
		EndTime:   op.Ended.UTC().Format(time.RFC3339),
		Name:      path.Base(op.Name),
		StartTime: op.Started.UTC().Format(time.RFC3339),
		Status:    statusSucceeded,
	}

	switch {
	case op.Canceled:
		body.Status = statusCanceled
	case op.Err != nil:
		_, code := operationError(op.Err)
		body.Status = statusFailed
		body.Error = &errorBody{Code: code, Message: op.Err.Message}
	}

	WriteJSON(w, http.StatusOK, body)
}

// WriteOperationResult answers a GET of op's result URL: the error of a
// failed operation, else what renderer makes of its result. A nil renderer,
// or a nil result, is an empty 200.
func WriteOperationResult(w http.ResponseWriter, op *opdriver.Operation, renderer ResultRenderer) {
	if op.Err != nil {
		status, code := operationError(op.Err)
		WriteError(w, status, code, op.Err.Message)

		return
	}

	var body json.RawMessage

	if renderer != nil {
		var err error
		if body, err = renderer.RenderOperationResult(op); err != nil {
			WriteCErr(w, err)
			return
		}
	}

	if body == nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	WriteJSON(w, http.StatusOK, body)
}

// operationError is the ARM status and code of a failed operation. The reason
// the provider gave is the code ARM documents for it.
func operationError(e *opdriver.Error) (status int, code string) {
	entry := errorTable().Resolve(cerrors.New(e.Code, ""))

	return entry.Status, cmp.Or(e.Reason, entry.Code)
}

type operationStartKey struct{}

// WithOperationStart returns ctx carrying the time an asynchronous operation
// was issued, so the handler that answers its status poll can report when it
// started instead of inventing a timestamp.
func WithOperationStart(ctx context.Context, start time.Time) context.Context {
	return context.WithValue(ctx, operationStartKey{}, start)
}

// OperationStart returns the issue time of the operation a poll request asks
// about. ok is false when the poll did not go through the operation registry.
func OperationStart(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(operationStartKey{}).(time.Time)

	return t, ok
}
