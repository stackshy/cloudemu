package azurearm

import (
	"encoding/xml"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// DataPlaneEntry is how a data plane with the {"error":{"code","message"}}
// body answers one error. Inner is the code of its innererror, if it has one.
type DataPlaneEntry struct {
	Status int
	Code   string
	Inner  string
}

// JSONDataPlaneEntry is how a data plane with a flat body answers one error.
// Field is the member that holds the code: "error_code" for Databricks, "code"
// for Cosmos DB.
type JSONDataPlaneEntry struct {
	Status int
	Code   string
	Field  string
}

// Data-plane codes that answer more than one error.
const (
	codeNotFound              = "NotFound"
	codeBadRequest            = "BadRequest"
	codeForbidden             = "Forbidden"
	codeInternalServerError   = "InternalServerError"
	codeNotImplemented        = "NotImplemented"
	codeUnauthorized          = "Unauthorized"
	codeConflict              = "Conflict"
	codeTooManyRequests       = "TooManyRequests"
	codeServiceUnavailable    = "ServiceUnavailable"
	codeInvalidState          = "INVALID_STATE"
	codeDirectoryNotEmpty     = "DIRECTORY_NOT_EMPTY"
	codeResourceDoesNotExist  = "RESOURCE_DOES_NOT_EXIST"
	codeResourceAlreadyExists = "RESOURCE_ALREADY_EXISTS"
	codeInvalidParameterValue = "INVALID_PARAMETER_VALUE"
	fieldErrorCode            = "error_code"
	fieldCode                 = "code"
)

// Reasons of a Databricks request refused before the workspace sees it.
const (
	ReasonDatabricksEndpointNotFound = "DatabricksEndpointNotFound"
	ReasonDatabricksMalformedRequest = "DatabricksMalformedRequest"
)

// DataPlaneErrors holds the answers the data planes with a nested error share.
// A service replaces the codes its REST reference documents.
// https://github.com/microsoft/api-guidelines/blob/vNext/azure/Guidelines.md#handling-errors
func DataPlaneErrors() wire.Table[DataPlaneEntry] {
	return wire.Table[DataPlaneEntry]{Codes: map[cerrors.Code]DataPlaneEntry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: codeConflict},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: codeBadRequest},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: codeConflict},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Code: codeForbidden},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Code: codeTooManyRequests},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Code: codeInternalServerError},
		cerrors.Unimplemented:      {Status: http.StatusNotImplemented, Code: codeNotImplemented},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Code: codeTooManyRequests},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Code: codeServiceUnavailable},
		cerrors.Unauthenticated:    {Status: http.StatusUnauthorized, Code: codeUnauthorized},
		cerrors.Aborted:            {Status: http.StatusPreconditionFailed, Code: codePreconditionFailed},
	}, Reasons: map[string]DataPlaneEntry{
		ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Code: ReasonMethodNotAllowed},
	}}
}

// CosmosErrors holds the answers of the Cosmos DB data plane.
// https://learn.microsoft.com/en-us/rest/api/cosmos-db/http-status-codes-for-cosmosdb
func CosmosErrors() wire.Table[JSONDataPlaneEntry] {
	return wire.Table[JSONDataPlaneEntry]{Codes: map[cerrors.Code]JSONDataPlaneEntry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeNotFound, Field: fieldCode},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: codeConflict, Field: fieldCode},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: codeBadRequest, Field: fieldCode},
		cerrors.FailedPrecondition: {Status: http.StatusPreconditionFailed, Code: codePreconditionFailed, Field: fieldCode},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Code: codeForbidden, Field: fieldCode},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Code: codeTooManyRequests, Field: fieldCode},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Code: codeInternalServerError, Field: fieldCode},
		cerrors.Unimplemented:      {Status: http.StatusNotImplemented, Code: codeNotImplemented, Field: fieldCode},
		cerrors.ResourceExhausted:  {Status: http.StatusForbidden, Code: codeForbidden, Field: fieldCode},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Code: codeServiceUnavailable, Field: fieldCode},
		cerrors.Unauthenticated:    {Status: http.StatusUnauthorized, Code: codeUnauthorized, Field: fieldCode},
		cerrors.Aborted:            {Status: http.StatusPreconditionFailed, Code: codePreconditionFailed, Field: fieldCode},
	}}
}

// DatabricksErrors holds the answers of the Databricks workspace APIs.
// https://docs.databricks.com/api/azure/workspace/introduction
func DatabricksErrors() wire.Table[JSONDataPlaneEntry] {
	return wire.Table[JSONDataPlaneEntry]{Codes: map[cerrors.Code]JSONDataPlaneEntry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeResourceDoesNotExist, Field: fieldErrorCode},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: codeResourceAlreadyExists, Field: fieldErrorCode},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: codeInvalidParameterValue, Field: fieldErrorCode},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: codeInvalidState, Field: fieldErrorCode},
		cerrors.PermissionDenied:   {Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Field: fieldErrorCode},
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Code: "REQUEST_LIMIT_EXCEEDED", Field: fieldErrorCode},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Field: fieldErrorCode},
		cerrors.Unimplemented:      {Status: http.StatusNotImplemented, Code: "NOT_IMPLEMENTED", Field: fieldErrorCode},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Code: "RESOURCE_EXHAUSTED", Field: fieldErrorCode},
		cerrors.Unavailable:        {Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Field: fieldErrorCode},
		cerrors.Unauthenticated:    {Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED", Field: fieldErrorCode},
		cerrors.Aborted:            {Status: http.StatusConflict, Code: "ABORTED", Field: fieldErrorCode},
	}, Reasons: map[string]JSONDataPlaneEntry{
		"MetastoreDoesNotExist": {Status: http.StatusNotFound, Code: "METASTORE_DOES_NOT_EXIST", Field: fieldErrorCode},
		codeDirectoryNotEmpty:   {Status: http.StatusBadRequest, Code: codeDirectoryNotEmpty, Field: fieldErrorCode},
		// An unknown DBFS stream handle.
		codeResourceDoesNotExist:         {Status: http.StatusBadRequest, Code: codeResourceDoesNotExist, Field: fieldErrorCode},
		ReasonDatabricksEndpointNotFound: {Status: http.StatusNotFound, Code: "ENDPOINT_NOT_FOUND", Field: fieldErrorCode},
		ReasonDatabricksMalformedRequest: {Status: http.StatusBadRequest, Code: "MALFORMED_REQUEST", Field: fieldErrorCode},
		ReasonMethodNotAllowed:           {Status: http.StatusMethodNotAllowed, Code: codeInvalidParameterValue, Field: fieldErrorCode},
	}}
}

// DatabricksFileErrors is DatabricksErrors for the Workspace and DBFS APIs,
// which answer 400 for an object that already exists.
func DatabricksFileErrors() wire.Table[JSONDataPlaneEntry] {
	return DatabricksErrors().With(wire.Table[JSONDataPlaneEntry]{Codes: map[cerrors.Code]JSONDataPlaneEntry{
		cerrors.AlreadyExists: {Status: http.StatusBadRequest, Code: codeResourceAlreadyExists, Field: fieldErrorCode},
	}})
}

type dataPlaneEnvelope struct {
	Error dataPlaneBody `json:"error"`
}

type dataPlaneBody struct {
	Code       string          `json:"code"`
	Message    string          `json:"message"`
	InnerError *dataPlaneInner `json:"innererror,omitempty"`
}

type dataPlaneInner struct {
	Code string `json:"code"`
}

// WriteDataPlaneError writes e with msg in the nested body.
func WriteDataPlaneError(w http.ResponseWriter, e DataPlaneEntry, msg string) {
	body := dataPlaneBody{Code: e.Code, Message: msg}
	if e.Inner != "" {
		body.InnerError = &dataPlaneInner{Code: e.Inner}
	}

	wire.NoteError(w, e.Code, msg)
	WriteJSON(w, e.Status, dataPlaneEnvelope{Error: body})
}

// WriteDataPlaneCErr writes err as errs answers it.
func WriteDataPlaneCErr(w http.ResponseWriter, errs wire.Table[DataPlaneEntry], err error) {
	WriteDataPlaneError(w, errs.Resolve(err), cerrors.Message(err))
}

// WriteJSONDataPlaneError writes e with msg in the flat body.
func WriteJSONDataPlaneError(w http.ResponseWriter, e JSONDataPlaneEntry, msg string) {
	wire.NoteError(w, e.Code, msg)
	WriteJSON(w, e.Status, map[string]string{e.Field: e.Code, "message": msg})
}

// WriteJSONDataPlaneCErr writes err as errs answers it.
func WriteJSONDataPlaneCErr(w http.ResponseWriter, errs wire.Table[JSONDataPlaneEntry], err error) {
	WriteJSONDataPlaneError(w, errs.Resolve(err), cerrors.Message(err))
}

// WriteServiceBusXMLCErr writes err in the Service Bus Atom/XML error envelope.
func WriteServiceBusXMLCErr(w http.ResponseWriter, err error) {
	e := Errors().Resolve(err)
	msg := cerrors.Message(err)

	var buf strings.Builder

	buf.WriteString("<Error><Code>" + strconv.Itoa(e.Status) + "</Code><Detail>")
	_ = xml.EscapeText(&buf, []byte(msg))
	buf.WriteString("</Detail></Error>")

	wire.NoteError(w, strconv.Itoa(e.Status), msg)
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(e.Status)
	_, _ = w.Write([]byte(buf.String()))
}
