package gcs

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcsxml"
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

func writeXMLErr(w http.ResponseWriter, err error) {
	var apiErr *storagedriver.GCSAPIError
	if errors.As(err, &apiErr) {
		gcsxml.WriteError(w, apiErr.Status, gcsxml.CodeOf(apiErr.Status), apiErr.Message)
		return
	}

	gcsxml.WriteCErr(w, err)
}

// isXMLRequest reports whether r is for the XML API, which serves
// /{bucket}/{object}. Everything else is the JSON API.
func isXMLRequest(r *http.Request) bool { return !strings.HasPrefix(r.URL.Path, jsonAPIPrefix) }

// writeReadError writes an error of an object read, which both APIs serve.
func writeReadError(w http.ResponseWriter, r *http.Request, status int, reason, msg string) {
	if isXMLRequest(r) {
		gcsxml.WriteError(w, status, gcsxml.CodeOf(status), msg)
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
