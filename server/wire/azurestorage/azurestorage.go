// Package azurestorage writes the error responses of the Azure Storage data
// planes: XML for blobs and queues, OData JSON for tables.
package azurestorage

import (
	"encoding/json"
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a storage service answers one error: the HTTP status and the
// code of the x-ms-error-code header and the body.
type Entry struct {
	Status int
	Code   string
}

// Codes that answer more than one error.
const (
	codeConditionNotMet = "ConditionNotMet"
	codeServerBusy      = "ServerBusy"
)

const errorCodeHeader = "X-Ms-Error-Code"

// Errors holds the answers the storage services share. A service replaces the
// codes that name its resources, such as BlobNotFound.
// https://learn.microsoft.com/en-us/rest/api/storageservices/common-rest-api-error-codes
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, "ResourceNotFound"},
		cerrors.AlreadyExists:      {http.StatusConflict, "ResourceAlreadyExists"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, "InvalidInput"},
		cerrors.FailedPrecondition: {http.StatusPreconditionFailed, codeConditionNotMet},
		cerrors.PermissionDenied:   {http.StatusForbidden, "AuthorizationFailure"},
		cerrors.Throttled:          {http.StatusServiceUnavailable, codeServerBusy},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalError"},
		cerrors.Unimplemented:      {http.StatusNotImplemented, "NotImplemented"},
		cerrors.ResourceExhausted:  {http.StatusServiceUnavailable, codeServerBusy},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, codeServerBusy},
		cerrors.Unauthenticated:    {http.StatusForbidden, "AuthenticationFailed"},
		cerrors.Aborted:            {http.StatusPreconditionFailed, codeConditionNotMet},
	}}
}

type errorXML struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

// WriteError writes the XML error of the blob and queue services.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	writeHead(w, "application/xml", status, code, msg)

	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(errorXML{Code: code, Message: msg})
}

// WriteCErr writes err as errs answers it, in the XML of the blob and queue
// services.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteError(w, e.Status, e.Code, cerrors.Message(err))
}

type tableError struct {
	ODataError struct {
		Code    string `json:"code"`
		Message struct {
			Lang  string `json:"lang"`
			Value string `json:"value"`
		} `json:"message"`
	} `json:"odata.error"`
}

// WriteTableError writes the OData JSON error of the table service.
func WriteTableError(w http.ResponseWriter, status int, code, msg string) {
	var e tableError
	e.ODataError.Code = code
	e.ODataError.Message.Lang = "en-US"
	e.ODataError.Message.Value = msg

	writeHead(w, "application/json", status, code, msg)

	_ = json.NewEncoder(w).Encode(e)
}

// WriteTableCErr writes err as errs answers it, in the OData JSON of the table
// service.
func WriteTableCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteTableError(w, e.Status, e.Code, cerrors.Message(err))
}

func writeHead(w http.ResponseWriter, contentType string, status int, code, msg string) {
	wire.NoteError(w, code, msg)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set(errorCodeHeader, code)
	w.WriteHeader(status)
}
