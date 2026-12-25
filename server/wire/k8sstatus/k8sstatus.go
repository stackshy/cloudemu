// Package k8sstatus writes Kubernetes API responses and errors. An error is a
// metav1.Status, the shape a real apiserver returns and client-go decodes
// into typed errors (kerrors.IsNotFound, IsAlreadyExists and the rest).
package k8sstatus

import (
	"encoding/json"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// contentType is the Kubernetes API server's default response content type.
const contentType = "application/json"

// statusMeta is the type of every error body.
func statusMeta() metav1.TypeMeta {
	return metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}
}

// Entry is the HTTP status and Status reason of an error.
type Entry struct {
	Status int
	Reason metav1.StatusReason
}

// Errors is the Kubernetes error table: each cloudemu code and documented
// Status reason with the HTTP status a real apiserver answers.
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{
		Codes: map[cerrors.Code]Entry{
			cerrors.NotFound:           {http.StatusNotFound, metav1.StatusReasonNotFound},
			cerrors.AlreadyExists:      {http.StatusConflict, metav1.StatusReasonAlreadyExists},
			cerrors.InvalidArgument:    {http.StatusBadRequest, metav1.StatusReasonBadRequest},
			cerrors.FailedPrecondition: {http.StatusConflict, metav1.StatusReasonConflict},
			cerrors.PermissionDenied:   {http.StatusForbidden, metav1.StatusReasonForbidden},
			cerrors.Throttled:          {http.StatusTooManyRequests, metav1.StatusReasonTooManyRequests},
			cerrors.Internal:           {http.StatusInternalServerError, metav1.StatusReasonInternalError},
			cerrors.Unimplemented:      {http.StatusNotImplemented, metav1.StatusReason("NotImplemented")},
			// A ResourceQuota that is used up answers 403 Forbidden.
			cerrors.ResourceExhausted: {http.StatusForbidden, metav1.StatusReasonForbidden},
			cerrors.Unavailable:       {http.StatusServiceUnavailable, metav1.StatusReasonServiceUnavailable},
			cerrors.Unauthenticated:   {http.StatusUnauthorized, metav1.StatusReasonUnauthorized},
			cerrors.Aborted:           {http.StatusConflict, metav1.StatusReasonConflict},
		},
		Reasons: map[string]Entry{
			string(metav1.StatusReasonExpired):          {http.StatusGone, metav1.StatusReasonExpired},
			string(metav1.StatusReasonGone):             {http.StatusGone, metav1.StatusReasonGone},
			string(metav1.StatusReasonInvalid):          {http.StatusUnprocessableEntity, metav1.StatusReasonInvalid},
			string(metav1.StatusReasonMethodNotAllowed): {http.StatusMethodNotAllowed, metav1.StatusReasonMethodNotAllowed},
		},
	}
}

// WriteError writes err as a Status through the error table, with the
// error's metav1.StatusDetails. An error that carries a whole Status, such as
// an admission webhook's denial, is written with that Status's code and
// reason.
func WriteError(w http.ResponseWriter, err error) {
	if st, ok := cerrors.DetailOf[*metav1.Status](err); ok {
		WriteStatus(w, int(st.Code), st.Reason, st.Message)

		return
	}

	e := Errors().Resolve(err)

	d, ok := cerrors.DetailOf[metav1.StatusDetails](err)
	if !ok {
		WriteStatus(w, e.Status, e.Reason, cerrors.Message(err))

		return
	}

	wire.NoteError(w, string(e.Reason), cerrors.Message(err))
	WriteJSON(w, e.Status, &metav1.Status{
		TypeMeta: statusMeta(),
		Status:   metav1.StatusFailure,
		Code:     int32(e.Status), //nolint:gosec // HTTP status codes fit in int32 trivially.
		Reason:   e.Reason,
		Message:  cerrors.Message(err),
		Details:  &d,
	})
}

// WriteJSON marshals v and writes it as a JSON response with the given
// status code. The Kubernetes Content-Type is always application/json.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(v)
}

// WriteStatus writes a metav1.Status response with the given code, reason,
// and message, matching what a real apiserver returns for errors. client-go
// decodes these as typed errors (kerrors.IsNotFound, IsAlreadyExists, etc.).
func WriteStatus(w http.ResponseWriter, code int, reason metav1.StatusReason, message string) {
	wire.NoteError(w, string(reason), message)
	WriteJSON(w, code, &metav1.Status{
		TypeMeta: statusMeta(),
		Status:   metav1.StatusFailure,
		Code:     int32(code), //nolint:gosec // HTTP status codes fit in int32 trivially.
		Reason:   reason,
		Message:  message,
	})
}

// WriteNotFound emits a 404 Status response.
func WriteNotFound(w http.ResponseWriter, message string) {
	WriteStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound, message)
}

// WriteAlreadyExists emits a 409 Status response.
func WriteAlreadyExists(w http.ResponseWriter, message string) {
	WriteStatus(w, http.StatusConflict, metav1.StatusReasonAlreadyExists, message)
}

// WriteBadRequest emits a 400 Status response.
func WriteBadRequest(w http.ResponseWriter, message string) {
	WriteStatus(w, http.StatusBadRequest, metav1.StatusReasonBadRequest, message)
}

// WriteInvalid emits a 422 Status response with field-level causes, matching
// what a real apiserver returns when a request fails validation (e.g. changing
// an immutable field). client-go decodes it as a typed error (kerrors.IsInvalid)
// and exposes the causes.
func WriteInvalid(w http.ResponseWriter, kind, name, message string, causes []metav1.StatusCause) {
	wire.NoteError(w, string(metav1.StatusReasonInvalid), message)
	WriteJSON(w, http.StatusUnprocessableEntity, &metav1.Status{
		TypeMeta: statusMeta(),
		Status:   metav1.StatusFailure,
		Code:     http.StatusUnprocessableEntity,
		Reason:   metav1.StatusReasonInvalid,
		Message:  message,
		Details: &metav1.StatusDetails{
			Kind:   kind,
			Name:   name,
			Causes: causes,
		},
	})
}

// WriteMethodNotAllowed emits a 405 Status response.
func WriteMethodNotAllowed(w http.ResponseWriter, message string) {
	WriteStatus(w, http.StatusMethodNotAllowed, metav1.StatusReasonMethodNotAllowed, message)
}
