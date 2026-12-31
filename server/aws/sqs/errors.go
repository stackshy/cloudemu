package sqs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Codes of the query protocol SQS once spoke, for the X-Amzn-Query-Error header.
const (
	errQueryCodeRequestThrottled = "RequestThrottled;Sender"
	errQueryCodeOverLimit        = "OverLimit;Sender"
)

// Error types that stand for one kind of bad request.
const (
	codeEmptyBatchRequest     = "EmptyBatchRequest"
	codeTooManyBatchEntries   = "TooManyEntriesInBatchRequest"
	codeBatchIDsNotDistinct   = "BatchEntryIdsNotDistinct"
	codeBatchRequestTooLong   = "BatchRequestTooLong"
	codeInvalidAttributeName  = "InvalidAttributeName"
	codeInvalidAttributeValue = "InvalidAttributeValue"
	codeInvalidReceiptHandle  = "ReceiptHandleIsInvalid"
	codeUnknownOperation      = "UnknownOperationException"
)

// errorTable holds the SQS errors that differ from the shared ones.
// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/APIReference/API_SendMessage.html#API_SendMessage_Errors
func errorTable() wire.Table[awsjson.Entry] {
	unsupported := awsjson.Entry{
		Status: http.StatusBadRequest, Type: "UnsupportedOperation", QueryCode: errQueryCodeUnsupportedOperation,
	}

	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: errNonExistentQueue, QueryCode: errQueryCodeNonExistentQueue},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "QueueNameExists", QueryCode: errQueryCodeQueueAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: errInvalidParameterValue},
		cerrors.FailedPrecondition: unsupported,
		cerrors.Unimplemented:      unsupported,
		cerrors.Throttled:          {Status: http.StatusBadRequest, Type: "RequestThrottled", QueryCode: errQueryCodeRequestThrottled},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: "OverLimit", QueryCode: errQueryCodeOverLimit},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalError"},
	}, Reasons: map[string]awsjson.Entry{
		codeEmptyBatchRequest:   {Status: http.StatusBadRequest, Type: codeEmptyBatchRequest, QueryCode: errQueryCodeEmptyBatchRequest},
		codeTooManyBatchEntries: {Status: http.StatusBadRequest, Type: codeTooManyBatchEntries, QueryCode: errQueryCodeTooManyBatchEntries},
		codeBatchIDsNotDistinct: {Status: http.StatusBadRequest, Type: codeBatchIDsNotDistinct, QueryCode: errQueryCodeBatchIDsNotDistinct},
		codeBatchRequestTooLong: {Status: http.StatusBadRequest, Type: codeBatchRequestTooLong, QueryCode: errQueryCodeBatchRequestTooLong},
	}}).With(wire.Table[awsjson.Entry]{Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			mqdriver.ReasonMissingParameter, mqdriver.ReasonInvalidMessageContents,
			codeInvalidAttributeName, codeInvalidAttributeValue, codeInvalidReceiptHandle, codeUnknownOperation,
		},
	})})
}

// moveTaskErrorTable holds the errors of the message move operations, whose
// missing resource is a move task or a queue named by its ARN.
func moveTaskErrorTable() wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound: {Status: http.StatusBadRequest, Type: "ResourceNotFoundException"},
	}})
}

// writeErr maps CloudEmu canonical errors to SQS-shaped HTTP error responses.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}

// writeMoveTaskErr maps canonical errors to the SQS message-move error codes.
func writeMoveTaskErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, moveTaskErrorTable(), err)
}

const codeMalformedQueryString = "MalformedQueryString"

// queryErrorTable holds the codes of a query request that never becomes a JSON
// request. The errors of an operation come from the JSON handler.
func queryErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{
		Codes:   map[cerrors.Code]awsquery.Entry{cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: errInvalidParameterValue}},
		Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeMalformedQueryString}}),
	})
}

// writeQueryErr writes err as SQS answers it in the query protocol.
func writeQueryErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, queryNamespace, queryErrorTable(), err)
}

// codecOf returns the codec of the protocol r speaks: JSON when it has an
// X-Amz-Target, as ServeHTTP decides, else the query protocol.
func codecOf(r *http.Request) server.Codec {
	if r.Header.Get("X-Amz-Target") == "" {
		return awsquery.Query(queryNamespace, queryErrorTable())
	}

	return awsjson.RPC(errorTable())
}
