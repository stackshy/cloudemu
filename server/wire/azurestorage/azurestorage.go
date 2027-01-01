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

// The storage codes a request is refused with for a reason of its own. Each is a
// reason and the code of the answer.
const (
	ReasonAuthorizationPermissionMismatch         = "AuthorizationPermissionMismatch"
	ReasonAuthorizationResourceTypeMismatch       = "AuthorizationResourceTypeMismatch"
	ReasonAuthorizationServiceMismatch            = "AuthorizationServiceMismatch"
	ReasonAuthorizationSourceIPMismatch           = "AuthorizationSourceIPMismatch"
	ReasonBlobAlreadyExists                       = "BlobAlreadyExists"
	ReasonCannotVerifyCopySource                  = "CannotVerifyCopySource"
	ReasonCommandsInBatchActOnDifferentPartitions = "CommandsInBatchActOnDifferentPartitions"
	ReasonContainerNotFound                       = "ContainerNotFound"
	ReasonEmptyMetadataKey                        = "EmptyMetadataKey"
	ReasonInvalidBlockList                        = "InvalidBlockList"
	ReasonInvalidDuplicateRow                     = "InvalidDuplicateRow"
	ReasonInvalidHeaderValue                      = "InvalidHeaderValue"
	ReasonInvalidMetadata                         = "InvalidMetadata"
	ReasonInvalidPageRange                        = "InvalidPageRange"
	ReasonInvalidQueryParameterValue              = "InvalidQueryParameterValue"
	ReasonInvalidRange                            = "InvalidRange"
	ReasonInvalidResourceName                     = "InvalidResourceName"
	ReasonInvalidURI                              = "InvalidUri"
	ReasonInvalidXMLDocument                      = "InvalidXmlDocument"
	ReasonKeyBasedAuthenticationNotPermitted      = "KeyBasedAuthenticationNotPermitted"
	ReasonMessageNotFound                         = "MessageNotFound"
	ReasonMethodNotAllowed                        = "MethodNotAllowed"
	ReasonMissingRequiredHeader                   = "MissingRequiredHeader"
	ReasonOutOfRangeInput                         = "OutOfRangeInput"
	ReasonOutOfRangeQueryParameterValue           = "OutOfRangeQueryParameterValue"
	ReasonPublicAccessNotPermitted                = "PublicAccessNotPermitted"
	ReasonResourceNotFound                        = "ResourceNotFound"
	ReasonTableAlreadyExists                      = "TableAlreadyExists"
	ReasonTableNotFound                           = "TableNotFound"
	ReasonUnauthorizedBlobOverwrite               = "UnauthorizedBlobOverwrite"
	ReasonUnsupportedHTTPVerb                     = "UnsupportedHttpVerb"
	ReasonUnsupportedQueryParameter               = "UnsupportedQueryParameter"
)

const errorCodeHeader = "X-Ms-Error-Code"

// Reasons returns the entries of the reasons that are storage codes themselves,
// listed by the status they answer with.
func Reasons(codes map[int][]string) map[string]Entry {
	return wire.Reasons(codes, func(status int, code string) Entry { return Entry{Status: status, Code: code} })
}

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
	}, Reasons: Reasons(map[int][]string{
		http.StatusBadRequest: {
			ReasonCommandsInBatchActOnDifferentPartitions,
			ReasonEmptyMetadataKey,
			ReasonInvalidBlockList,
			ReasonInvalidDuplicateRow,
			ReasonInvalidHeaderValue,
			ReasonInvalidMetadata,
			ReasonInvalidQueryParameterValue,
			ReasonInvalidResourceName,
			ReasonInvalidURI,
			ReasonInvalidXMLDocument,
			ReasonMissingRequiredHeader,
			ReasonOutOfRangeInput,
			ReasonOutOfRangeQueryParameterValue,
			ReasonUnsupportedQueryParameter,
		},
		http.StatusForbidden: {
			ReasonAuthorizationPermissionMismatch,
			ReasonAuthorizationResourceTypeMismatch,
			ReasonAuthorizationServiceMismatch,
			ReasonAuthorizationSourceIPMismatch,
			ReasonKeyBasedAuthenticationNotPermitted,
			ReasonUnauthorizedBlobOverwrite,
		},
		http.StatusNotFound: {
			ReasonCannotVerifyCopySource,
			ReasonContainerNotFound,
			ReasonMessageNotFound,
			ReasonResourceNotFound,
			ReasonTableNotFound,
		},
		http.StatusMethodNotAllowed: {
			ReasonMethodNotAllowed,
			ReasonUnsupportedHTTPVerb,
		},
		http.StatusConflict: {
			ReasonBlobAlreadyExists,
			ReasonPublicAccessNotPermitted,
			ReasonTableAlreadyExists,
		},
		http.StatusRequestedRangeNotSatisfiable: {
			ReasonInvalidPageRange,
			ReasonInvalidRange,
		},
	})}
}

type errorXML struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

// writeError writes the XML error of the blob and queue services.
func writeError(w http.ResponseWriter, e Entry, msg string) {
	writeHead(w, "application/xml", e, msg)

	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(errorXML{Code: e.Code, Message: msg})
}

// WriteCErr writes err as errs answers it, in the XML of the blob and queue
// services.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	writeError(w, errs.Resolve(err), cerrors.Message(err))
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

// writeTableError writes the OData JSON error of the table service.
func writeTableError(w http.ResponseWriter, e Entry, msg string) {
	var body tableError
	body.ODataError.Code = e.Code
	body.ODataError.Message.Lang = "en-US"
	body.ODataError.Message.Value = msg

	writeHead(w, "application/json", e, msg)

	_ = json.NewEncoder(w).Encode(body)
}

// WriteTableCErr writes err as errs answers it, in the OData JSON of the table
// service.
func WriteTableCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	writeTableError(w, errs.Resolve(err), cerrors.Message(err))
}

func writeHead(w http.ResponseWriter, contentType string, e Entry, msg string) {
	wire.NoteError(w, e.Code, msg)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set(errorCodeHeader, e.Code)
	w.WriteHeader(e.Status)
}
