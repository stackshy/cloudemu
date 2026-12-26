// Package ocmrest writes the errors of the OpenShift Cluster Manager (OCM) REST
// API.
package ocmrest

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

const (
	codePrefix = "CLUSTERS-MGMT-"
	// errorsPath is the collection OCM links an error's href under.
	errorsPath = "/api/clusters_mgmt/v1/errors/"
)

// Entry is how OCM answers one error: the HTTP status, which is also the error
// id, and the code built from it.
type Entry struct {
	Status int
	Code   string
}

func entry(status int) Entry {
	return Entry{Status: status, Code: codePrefix + strconv.Itoa(status)}
}

// Errors holds the OCM answer of every error code.
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           entry(http.StatusNotFound),
		cerrors.AlreadyExists:      entry(http.StatusConflict),
		cerrors.InvalidArgument:    entry(http.StatusBadRequest),
		cerrors.FailedPrecondition: entry(http.StatusConflict),
		cerrors.PermissionDenied:   entry(http.StatusForbidden),
		cerrors.Throttled:          entry(http.StatusTooManyRequests),
		cerrors.Internal:           entry(http.StatusInternalServerError),
		cerrors.Unimplemented:      entry(http.StatusNotImplemented),
		cerrors.ResourceExhausted:  entry(http.StatusForbidden),
		cerrors.Unavailable:        entry(http.StatusServiceUnavailable),
		cerrors.Unauthenticated:    entry(http.StatusUnauthorized),
		cerrors.Aborted:            entry(http.StatusConflict),
	}}
}

type errorBody struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Href   string `json:"href"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// WriteError writes an OCM error. The reason is the text rosa prints.
func WriteError(w http.ResponseWriter, status int, reason string) {
	e := entry(status)
	id := strconv.Itoa(status)

	wire.NoteError(w, e.Code, reason)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Kind: "Error", ID: id, Href: errorsPath + id, Code: e.Code, Reason: reason})
}

// WriteCErr writes the answer Errors holds for err.
func WriteCErr(w http.ResponseWriter, err error) {
	WriteError(w, Errors().Resolve(err).Status, cerrors.Message(err))
}
