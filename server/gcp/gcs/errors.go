package gcs

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const reasonConflict = "conflict"

// errorTable holds the answers of the JSON API that differ from the shared ones.
// Cloud Storage refuses to delete a bucket in use with 409, not 412.
// https://cloud.google.com/storage/docs/json_api/v1/status-codes
func errorTable() wire.Table[gcprest.Entry] {
	return gcprest.Errors().With(wire.Table[gcprest.Entry]{Codes: map[cerrors.Code]gcprest.Entry{
		cerrors.AlreadyExists:      {HTTP: http.StatusConflict, Reason: reasonConflict},
		cerrors.FailedPrecondition: {HTTP: http.StatusConflict, Reason: reasonConflict},
		cerrors.Aborted:            {HTTP: http.StatusConflict, Reason: reasonConflict},
	}})
}

func writeError(w http.ResponseWriter, status int, reason, msg string) {
	gcprest.WriteError(gcprest.Legacy(w), status, reason, msg)
}

func writeErr(w http.ResponseWriter, err error) {
	var apiErr *storagedriver.GCSAPIError
	if errors.As(err, &apiErr) {
		writeError(w, apiErr.Status, apiErr.Reason, apiErr.Message)
		return
	}

	e := errorTable().Resolve(err)
	writeError(w, e.HTTP, e.Reason, cerrors.Message(err))
}

// xmlEntry is how the XML API answers one error.
type xmlEntry struct {
	Status int
	Code   string
}

// xmlErrors holds the answers of the XML API to an object read.
// https://cloud.google.com/storage/docs/xml-api/reference-status
func xmlErrors() wire.Table[xmlEntry] {
	return wire.Table[xmlEntry]{
		Codes: map[cerrors.Code]xmlEntry{
			cerrors.NotFound:           {http.StatusNotFound, "NoSuchKey"},
			cerrors.AlreadyExists:      {http.StatusConflict, xmlCode(http.StatusConflict)},
			cerrors.InvalidArgument:    {http.StatusBadRequest, xmlCode(http.StatusBadRequest)},
			cerrors.FailedPrecondition: {http.StatusPreconditionFailed, xmlCode(http.StatusPreconditionFailed)},
			cerrors.PermissionDenied:   {http.StatusForbidden, xmlCode(http.StatusForbidden)},
			cerrors.Throttled:          {http.StatusTooManyRequests, xmlCode(http.StatusTooManyRequests)},
			cerrors.Internal:           {http.StatusInternalServerError, xmlCode(http.StatusInternalServerError)},
			cerrors.Unimplemented:      {http.StatusNotImplemented, xmlCode(http.StatusNotImplemented)},
			cerrors.ResourceExhausted:  {http.StatusTooManyRequests, xmlCode(http.StatusTooManyRequests)},
			cerrors.Unavailable:        {http.StatusServiceUnavailable, xmlCode(http.StatusServiceUnavailable)},
			cerrors.Unauthenticated:    {http.StatusUnauthorized, xmlCode(http.StatusUnauthorized)},
			cerrors.Aborted:            {http.StatusConflict, xmlCode(http.StatusConflict)},
		},
		Reasons: map[string]xmlEntry{
			storagedriver.GCSReasonNoSuchBucket: {http.StatusNotFound, storagedriver.GCSReasonNoSuchBucket},
		},
	}
}

// xmlCode is the XML API's error code for a status without a more precise one.
func xmlCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "InvalidArgument"
	case http.StatusUnauthorized:
		return "AuthenticationRequired"
	case http.StatusForbidden:
		return "AccessDenied"
	case http.StatusNotFound:
		return "NoSuchKey"
	case http.StatusConflict:
		return "OperationAborted"
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return "SlowDown"
	case http.StatusRequestedRangeNotSatisfiable:
		return "InvalidRange"
	case http.StatusInternalServerError:
		return "InternalError"
	default:
		return strings.ReplaceAll(http.StatusText(status), " ", "")
	}
}

type xmlError struct {
	XMLName struct{} `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

func writeXMLError(w http.ResponseWriter, status int, code, msg string) {
	wire.NoteError(w, code, msg)
	wire.WriteXML(w, status, xmlError{Code: code, Message: msg})
}

func writeXMLErr(w http.ResponseWriter, err error) {
	var apiErr *storagedriver.GCSAPIError
	if errors.As(err, &apiErr) {
		writeXMLError(w, apiErr.Status, xmlCode(apiErr.Status), apiErr.Message)
		return
	}

	e := xmlErrors().Resolve(err)
	writeXMLError(w, e.Status, e.Code, cerrors.Message(err))
}

// isXMLRequest reports whether r is for the XML API, which serves
// /{bucket}/{object}. Everything else is the JSON API.
func isXMLRequest(r *http.Request) bool { return !strings.HasPrefix(r.URL.Path, jsonAPIPrefix) }

// writeReadError writes an error of an object read, which both APIs serve.
func writeReadError(w http.ResponseWriter, r *http.Request, status int, reason, msg string) {
	if isXMLRequest(r) {
		writeXMLError(w, status, xmlCode(status), msg)
		return
	}

	writeError(w, status, reason, msg)
}

func writeReadErr(w http.ResponseWriter, r *http.Request, err error) {
	if isXMLRequest(r) {
		writeXMLErr(w, err)
		return
	}

	writeErr(w, err)
}
