// Package awsjson writes AWS JSON protocol (awsJson1.0/1.1) error responses.
package awsjson

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/internal/jsonerror"
)

// WriteError writes a JSON error response with the given status. It sets
// both the `__type` body member and the `X-Amzn-Errortype` HTTP header: real
// AWS awsJson1.0/1.1 services emit the header on every error, and botocore /
// the AWS CLI read it (preferring it over the body) to resolve the modeled
// exception type, so omitting it leaves those clients unable to recognize the
// error, even though the Go SDK falls back to the body.
func WriteError(w http.ResponseWriter, status int, errType, msg string) {
	WriteErrorFields(w, status, errType, msg, nil)
}

// WriteErrorQueryCompat writes a JSON error response like WriteError, plus
// the X-Amzn-Query-Error header that AWS services migrated from the legacy
// Query protocol to AwsJson (the "awsQueryCompatible" Smithy trait) emit on
// every error response. Real aws-sdk-go-v2 exception types read this header
// to override their ErrorCode() back to the original Query-protocol code (e.g.
// "AWS.SimpleQueueService.NonExistentQueue" instead of the JSON shape name
// "QueueDoesNotExist"); tools that still match on the legacy code, including
// terraform-provider-aws's SQS delete/create waiters, rely on it, so omitting
// it leaves those SDK code paths unable to recognize the error at all.
// queryCode must be "<legacy code>;Sender" or "<legacy code>;Receiver",
// matching the header's documented format.
func WriteErrorQueryCompat(w http.ResponseWriter, status int, errType, queryCode, msg string) {
	w.Header().Set("X-Amzn-Query-Error", queryCode)
	WriteErrorFields(w, status, errType, msg, nil)
}

// WriteErrorFields writes a JSON error response carrying additional
// top-level members alongside __type and Message. DynamoDB uses this for
// ConditionalCheckFailedException, which returns the conflicting item in an
// Item member when ReturnValuesOnConditionCheckFailure=ALL_OLD.
func WriteErrorFields(w http.ResponseWriter, status int, errType, msg string, extra map[string]any) {
	wire.NoteError(w, errType, msg)
	jsonerror.Write(w, status, errType, msg, extra)
}
