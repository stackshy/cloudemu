package azurearm

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The poll URL headers: ARM's own, in ARM's spelling, and the one of the
// services that follow the Azure REST guidelines instead.
const (
	asyncOperationHeader    = "Azure-AsyncOperation"
	operationLocationHeader = "Operation-Location"
)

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

// DetailRenderer is a ResultRenderer of a service whose failed operations
// report inner errors.
type DetailRenderer interface {
	// RenderErrorDetails returns the JSON of error.details, from the Detail of
	// the record.
	RenderErrorDetails(op *opdriver.Operation) (json.RawMessage, error)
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

	// The scheme and host come first, so p can never name another host.
	pollURL := func(p string) string {
		u := url.URL{Path: p}
		poll := requestScheme(r) + "://" + r.Host + u.EscapedPath()

		if v := r.URL.Query().Get("api-version"); v != "" {
			poll += "?" + url.Values{"api-version": {v}}.Encode()
		}

		return poll
	}

	header := asyncOperationHeader
	if op.Kind == opdriver.KindARMOpLocation {
		header = operationLocationHeader
	}

	location := op.ResultPath

	if location == op.Name {
		location = armCase(&op)
	} else {
		// Assigned directly to keep ARM's spelling of the header.
		w.Header()[header] = []string{pollURL(armCase(&op))}
	}

	if location != "" {
		w.Header().Set("Location", pollURL(location))
	}

	w.Header().Set(retryAfterHeader, "0")
}

// WriteAsyncDelete answers a DELETE that ARM runs as a long-running operation:
// 202 with the poll URL of the operation the call started. A call that started
// none, as for a resource that was not there, is a finished delete: 204.
func WriteAsyncDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := opdriver.SlotFrom(r.Context()).Operation(); !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	AcceptAsync(w, r)
	w.WriteHeader(http.StatusAccepted)
}

// WriteAsyncUpdate answers a PATCH that ARM runs as a long-running operation:
// 202 with the resource and the poll URL of the operation the call started, and
// 200 when it started none.
func WriteAsyncUpdate(w http.ResponseWriter, r *http.Request, resource any) {
	status := http.StatusOK
	if _, ok := opdriver.SlotFrom(r.Context()).Operation(); ok {
		status = http.StatusAccepted

		AcceptAsync(w, r)
	}

	WriteJSON(w, status, resource)
}

// armCase returns the poll path of op, whose name is in lower case, in the
// spelling ARM sends. The resource provider answers in camel case, ARM itself
// (/subscriptions/{sub}/operationresults/{id}) in lower case.
func armCase(op *opdriver.Operation) string {
	sub, rest, ok := strings.Cut(op.Name, "/providers/")
	if !ok {
		return op.Name
	}

	rest = strings.NewReplacer(
		"/operationstatuses/", "/operationStatuses/",
		"/operationresults/", "/operationResults/",
		"/azureasyncoperation/", "/azureAsyncOperation/",
		"/whatifoperationresults/", "/whatIfOperationResults/",
	).Replace(strings.TrimPrefix(rest, strings.ToLower(op.Service)))

	return sub + "/providers/" + op.Service + rest
}

// operationStatus is the body of an operation status poll.
type operationStatus struct {
	EndTime   string          `json:"endTime"`
	Error     *operationFault `json:"error,omitempty"`
	Name      string          `json:"name"`
	StartTime string          `json:"startTime"`
	Status    string          `json:"status"`
}

// operationFault is the error of a failed operation.
type operationFault struct {
	errorBody
	Details json.RawMessage `json:"details,omitempty"`
}

// WriteOperationStatus answers a poll of op's status URL. The poll itself
// succeeds whatever became of the operation, so the reply is always 200.
// details are the inner errors of a failed operation, nil when it has none.
func WriteOperationStatus(w http.ResponseWriter, op *opdriver.Operation, details json.RawMessage) {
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
		code := operationError(op.Err).Code
		body.Status = statusFailed
		body.Error = &operationFault{errorBody: errorBody{Code: code, Message: op.Err.Message}, Details: details}
	}

	WriteJSON(w, http.StatusOK, body)
}

// WriteOperationResult answers a GET of op's result URL: the error of a
// failed operation, else what renderer makes of its result. A nil renderer,
// or a nil result, is an empty 200.
func WriteOperationResult(w http.ResponseWriter, op *opdriver.Operation, renderer ResultRenderer) {
	if op.Err != nil {
		WriteError(w, operationError(op.Err), op.Err.Message)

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
func operationError(e *opdriver.Error) Entry {
	entry := Errors().Resolve(cerrors.New(e.Code, ""))

	entry.Code = cmp.Or(e.Reason, entry.Code)

	return entry
}
