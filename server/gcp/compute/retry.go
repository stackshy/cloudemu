package compute

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Retries answers a change that was already made under the same requestId with
// the operation of the first request, as Compute Engine does. Every other
// request goes to the Handler.
type Retries struct {
	*Handler
	ops opdriver.Operations
}

// NewRetries returns h with retries looked up in ops.
func NewRetries(h *Handler, ops opdriver.Operations) *Retries { return &Retries{Handler: h, ops: ops} }

// ServeHTTP answers a retry, or passes the request on. Only a change that
// succeeds is answered again, so the retry of a failed one runs.
func (h *Retries) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, ok := retryable(r)
	if !ok {
		h.Handler.ServeHTTP(w, r)
		return
	}

	op, err := h.ops.FirstOperation(r.Context(), c.RequestID, c.Type, c.Target())
	if err == nil {
		gcprest.WriteJSON(w, http.StatusOK, gcprest.ComputeOperation(op, hostFromRequest(r)))
		return
	}

	if !cerrors.IsNotFound(err) {
		gcprest.WriteCErr(gcprest.Legacy(w), err)
		return
	}

	sw := &statusWriter{ResponseWriter: w}
	h.Handler.ServeHTTP(sw, r)

	if sw.status >= http.StatusBadRequest {
		h.forget(r.Context())
	}
}

// retryable returns the change r asks for. ok is false when r has no requestId,
// or has a method that its URL does not take.
func retryable(r *http.Request) (c computeop.Change, ok bool) {
	rp, ok := gcprest.ParsePath(r.URL.Path)
	if !ok || !takesMethod(&rp, r.Method) {
		return c, false
	}

	c, ok = computeop.Request(gcprest.WithComputeChange(r, &rp).Context())

	return c, ok && c.RequestID != ""
}

// takesMethod reports whether a change with method can go to the URL of rp.
func takesMethod(rp *gcprest.ResourcePath, method string) bool {
	switch method {
	case http.MethodPost:
		return rp.Action != "" || rp.ResourceName == ""
	case http.MethodPut, http.MethodDelete:
		return rp.ResourceName != "" && rp.Action == ""
	case http.MethodPatch:
		return rp.ResourceName != "" && (rp.Action == "" || isPatchVerb(strings.ToLower(rp.Action)))
	default:
		return false
	}
}

// forget removes the operation a failed request recorded on the way, also when
// the client is gone. A concurrent request with the same requestId keeps its own.
func (h *Retries) forget(ctx context.Context) {
	if op, ok := opdriver.SlotFrom(ctx).Operation(); ok {
		_ = h.ops.DeleteOperation(context.WithoutCancel(ctx), op.Name)
	}
}

// statusWriter keeps the status of the response.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
