// Package gcsxml writes the errors of the Cloud Storage XML API.
package gcsxml

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// The codes of a missing resource. The first is also the error reason that
// tells a missing bucket from a missing object.
const (
	CodeNoSuchBucket = "NoSuchBucket"
	codeNoSuchKey    = "NoSuchKey"
)

// ReasonRange is a read past the end of the object.
const ReasonRange = "requestedRangeNotSatisfiable"

// Entry is how the XML API answers one error.
type Entry struct {
	Status int
	Code   string
}

// Errors holds the answers of the XML API to an object read.
// https://cloud.google.com/storage/docs/xml-api/reference-status
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{
		Codes: map[cerrors.Code]Entry{
			cerrors.NotFound:           {http.StatusNotFound, codeNoSuchKey},
			cerrors.AlreadyExists:      entryOf(http.StatusConflict),
			cerrors.InvalidArgument:    entryOf(http.StatusBadRequest),
			cerrors.FailedPrecondition: entryOf(http.StatusPreconditionFailed),
			cerrors.PermissionDenied:   entryOf(http.StatusForbidden),
			cerrors.Throttled:          entryOf(http.StatusTooManyRequests),
			cerrors.Internal:           entryOf(http.StatusInternalServerError),
			cerrors.Unimplemented:      entryOf(http.StatusNotImplemented),
			cerrors.ResourceExhausted:  entryOf(http.StatusTooManyRequests),
			cerrors.Unavailable:        entryOf(http.StatusServiceUnavailable),
			cerrors.Unauthenticated:    entryOf(http.StatusUnauthorized),
			cerrors.Aborted:            entryOf(http.StatusConflict),
		},
		Reasons: map[string]Entry{
			CodeNoSuchBucket:               {http.StatusNotFound, CodeNoSuchBucket},
			ReasonRange:                    entryOf(http.StatusRequestedRangeNotSatisfiable),
			gcprest.ReasonMethodNotAllowed: entryOf(http.StatusMethodNotAllowed),
		},
	}
}

func entryOf(status int) Entry { return Entry{status, codeOf(status)} }

// codeOf is the XML API's error code for a status without a more precise one.
func codeOf(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "InvalidArgument"
	case http.StatusUnauthorized:
		return "AuthenticationRequired"
	case http.StatusForbidden:
		return "AccessDenied"
	case http.StatusNotFound:
		return codeNoSuchKey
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

// WriteCErr writes the XML API's answer for err.
func WriteCErr(w http.ResponseWriter, err error) {
	e, msg := Errors().Resolve(err), cerrors.Message(err)

	wire.NoteError(w, e.Code, msg)
	wire.WriteXML(w, e.Status, xmlError{Code: e.Code, Message: msg})
}
