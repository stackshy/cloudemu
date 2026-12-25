// Package awsjson writes AWS JSON protocol (awsJson1.0/1.1) error responses.
package awsjson

import (
	"encoding/json"
	"net/http"
)

// The body members of every awsJson error.
const (
	typeMember    = "__type"
	messageMember = "Message"
)

// WriteError writes a JSON error response with the given status. It sets
// both the `__type` body member and the `X-Amzn-Errortype` HTTP header: real
// AWS awsJson1.0/1.1 services emit the header on every error, and botocore /
// the AWS CLI read it (preferring it over the body) to resolve the modeled
// exception type, so omitting it leaves those clients unable to recognize the
// error, even though the Go SDK falls back to the body.
func WriteError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	json.NewEncoder(w).Encode(map[string]string{ //nolint:errcheck // best-effort response
		typeMember:    errType,
		messageMember: msg,
	})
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
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.Header().Set("X-Amzn-Errortype", errType)
	w.Header().Set("x-amzn-query-error", queryCode)
	w.WriteHeader(status)

	json.NewEncoder(w).Encode(map[string]string{ //nolint:errcheck // best-effort response
		typeMember:    errType,
		messageMember: msg,
	})
}

// WriteErrorFields writes a JSON error response carrying additional
// top-level members alongside __type and Message. DynamoDB uses this for
// ConditionalCheckFailedException, which returns the conflicting item in an
// Item member when ReturnValuesOnConditionCheckFailure=ALL_OLD.
func WriteErrorFields(w http.ResponseWriter, status int, errType, msg string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.Header().Set("X-Amzn-Errortype", errType)
	w.WriteHeader(status)

	body := map[string]any{
		typeMember:    errType,
		messageMember: msg,
	}
	for k, v := range extra {
		body[k] = v
	}

	json.NewEncoder(w).Encode(body) //nolint:errcheck // best-effort response
}
