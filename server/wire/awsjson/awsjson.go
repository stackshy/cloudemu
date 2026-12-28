// Package awsjson writes AWS JSON protocol (awsJson1.0/1.1) error responses.
package awsjson

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/internal/jsonerror"
)

// writeErrorQueryCompat writes the answer e like WriteErrorFields, plus
// the X-Amzn-Query-Error header that AWS services migrated from the legacy
// Query protocol to AwsJson (the "awsQueryCompatible" Smithy trait) emit on
// every error response. Real aws-sdk-go-v2 exception types read this header
// to override their ErrorCode() back to the original Query-protocol code (e.g.
// "AWS.SimpleQueueService.NonExistentQueue" instead of the JSON shape name
// "QueueDoesNotExist"); tools that still match on the legacy code, including
// terraform-provider-aws's SQS delete/create waiters, rely on it, so omitting
// it leaves those SDK code paths unable to recognize the error at all.
// e.QueryCode must be "<legacy code>;Sender" or "<legacy code>;Receiver",
// matching the header's documented format.
func writeErrorQueryCompat(w http.ResponseWriter, e Entry, msg string) {
	w.Header().Set("X-Amzn-Query-Error", e.QueryCode)
	WriteErrorFields(w, e, msg, nil)
}

// WriteErrorFields writes the answer e, with the `__type` body member and the
// X-Amzn-Errortype header that awsJson1.0/1.1 services emit on every error.
// botocore and the AWS CLI read the header before the body to resolve the modeled
// exception, so without it they do not recognize the error. extra holds additional
// top-level members alongside __type and Message. DynamoDB uses this for
// ConditionalCheckFailedException, which returns the conflicting item in an
// Item member when ReturnValuesOnConditionCheckFailure=ALL_OLD.
func WriteErrorFields(w http.ResponseWriter, e Entry, msg string, extra map[string]any) {
	wire.NoteError(w, e.Type, msg)
	jsonerror.Write(w, e.Status, e.Type, msg, extra)
}
