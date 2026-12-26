// Package awsrestxml writes the errors of the AWS REST-XML protocol. S3 sends
// an <Error> root; S3 Control, Route 53 and CloudFront wrap it in an
// <ErrorResponse>.
package awsrestxml

import (
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// Entry is how a REST-XML service answers one error: the HTTP status and the
// error code.
type Entry struct {
	Status int
	Code   string
}

// Codes that both error shapes send.
const (
	codeAccessDenied       = "AccessDenied"
	codeInvalidArgument    = "InvalidArgument"
	codeNotImplemented     = "NotImplemented"
	codeServiceUnavailable = "ServiceUnavailable"
)

// S3Errors holds the S3 answers. S3 Control starts from them too.
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html
func S3Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, "NoSuchKey"},
		cerrors.AlreadyExists:      {http.StatusConflict, "BucketAlreadyOwnedByYou"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, codeInvalidArgument},
		cerrors.FailedPrecondition: {http.StatusConflict, "BucketNotEmpty"},
		cerrors.PermissionDenied:   {http.StatusForbidden, codeAccessDenied},
		cerrors.Throttled:          {http.StatusServiceUnavailable, "SlowDown"},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalError"},
		cerrors.Unimplemented:      {http.StatusNotImplemented, codeNotImplemented},
		cerrors.ResourceExhausted:  {http.StatusBadRequest, "TooManyBuckets"},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, codeServiceUnavailable},
		cerrors.Unauthenticated:    {http.StatusForbidden, "InvalidAccessKeyId"},
		cerrors.Aborted:            {http.StatusConflict, "OperationAborted"},
	}}
}

// ErrorResponseErrors holds the answers Route 53 and CloudFront share. Each
// replaces the codes its own API reference documents.
// https://docs.aws.amazon.com/Route53/latest/APIReference/CommonErrors.html
func ErrorResponseErrors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, "NoSuchResource"},
		cerrors.AlreadyExists:      {http.StatusConflict, "EntityAlreadyExists"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, codeInvalidArgument},
		cerrors.FailedPrecondition: {http.StatusPreconditionFailed, "PreconditionFailed"},
		cerrors.PermissionDenied:   {http.StatusForbidden, codeAccessDenied},
		cerrors.Throttled:          {http.StatusBadRequest, "Throttling"},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalFailure"},
		cerrors.Unimplemented:      {http.StatusNotImplemented, codeNotImplemented},
		cerrors.ResourceExhausted:  {http.StatusBadRequest, "LimitExceeded"},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, codeServiceUnavailable},
		cerrors.Unauthenticated:    {http.StatusForbidden, "InvalidClientTokenId"},
		cerrors.Aborted:            {http.StatusConflict, "ConcurrentModification"},
	}}
}

type s3Error struct {
	XMLName   xml.Name `xml:"Error"`
	Code      string   `xml:"Code"`
	Message   string   `xml:"Message"`
	RequestID string   `xml:"RequestId,omitempty"`
}

type errorResponse struct {
	XMLName   xml.Name      `xml:"ErrorResponse"`
	Namespace string        `xml:"xmlns,attr,omitempty"`
	Error     responseError `xml:"Error"`
	RequestID string        `xml:"RequestId"`
}

type responseError struct {
	Type    string `xml:"Type"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// WriteS3Error writes an S3 error.
func WriteS3Error(w http.ResponseWriter, status int, code, message string) {
	WriteErrorBody(w, status, code, message, s3Error{Code: code, Message: message})
}

// WriteS3CErr writes the answer errs holds for err as an S3 error.
func WriteS3CErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteS3Error(w, e.Status, e.Code, cerrors.Message(err))
}

// WriteErrorResponse writes an <ErrorResponse> in the service's XML namespace.
// A 5xx is the service's fault, everything else the caller's.
func WriteErrorResponse(w http.ResponseWriter, namespace string, status int, code, message string) {
	fault := awsquery.FaultSender
	if status >= http.StatusInternalServerError {
		fault = awsquery.FaultReceiver
	}

	WriteErrorBody(w, status, code, message, errorResponse{
		Namespace: namespace,
		Error:     responseError{Type: fault, Code: code, Message: message},
		RequestID: awsquery.RequestID,
	})
}

// WriteErrorResponseCErr writes the answer errs holds for err as an
// <ErrorResponse> in the service's XML namespace.
func WriteErrorResponseCErr(w http.ResponseWriter, namespace string, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteErrorResponse(w, namespace, e.Status, e.Code, cerrors.Message(err))
}

// WriteErrorBody writes an error whose document has its own elements, such as
// the storage class of an InvalidObjectState.
func WriteErrorBody(w http.ResponseWriter, status int, code, message string, body any) {
	wire.NoteError(w, code, message)
	wire.WriteXML(w, status, body)
}

// WriteNotImplemented answers a REST request that no handler claims.
func WriteNotImplemented(w http.ResponseWriter, message string) {
	WriteErrorBody(w, http.StatusNotImplemented, codeNotImplemented, message,
		s3Error{Code: codeNotImplemented, Message: message, RequestID: awsquery.RequestID})
}
