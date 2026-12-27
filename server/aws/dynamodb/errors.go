package dynamodb

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// typeResourceInUse answers more than one error.
const typeResourceInUse = "ResourceInUseException"

const (
	codeConditionalCheckFailed = "ConditionalCheckFailedException"
	codeExpiredIterator        = "ExpiredIteratorException"
	codeResourceNotFound       = "ResourceNotFoundException"
	codeTransactionCanceled    = "com.amazonaws.dynamodb.v20120810#TransactionCanceledException"
)

// errorTable holds the DynamoDB exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/Programming.Errors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{
		Codes: map[cerrors.Code]awsjson.Entry{
			cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeResourceInUse},
			cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeResourceInUse},
			cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerError"},
			cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "TransactionConflictException"},
		},
		Reasons: map[string]awsjson.Entry{
			codeConditionalCheckFailed:                 {Status: http.StatusBadRequest, Type: codeConditionalCheckFailed},
			codeExpiredIterator:                        {Status: http.StatusBadRequest, Type: codeExpiredIterator},
			codeResourceNotFound:                       {Status: http.StatusBadRequest, Type: codeResourceNotFound},
			codeTransactionCanceled:                    {Status: http.StatusBadRequest, Type: codeTransactionCanceled},
			dbdriver.ReasonIdempotentParameterMismatch: {Status: http.StatusBadRequest, Type: "IdempotentParameterMismatchException"},
		},
	})
}

// backupErrorTable holds the backup and restore exceptions: a failed
// precondition means point-in-time recovery is off. notFoundEx names what the
// operation misses, a backup or a table.
func backupErrorTable(notFoundEx string) wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: notFoundEx},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "TableAlreadyExistsException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "PointInTimeRecoveryUnavailableException"},
	}})
}

// globalTableErrorTable holds the global table exceptions: a failed
// precondition is a missing replica on update. notFoundEx is
// TableNotFoundException on create and GlobalTableNotFoundException elsewhere.
func globalTableErrorTable(notFoundEx string) wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: notFoundEx},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: alreadyExistsEx(notFoundEx)},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "ReplicaNotFoundException"},
	}})
}

func alreadyExistsEx(notFoundEx string) string {
	if notFoundEx == "TableNotFoundException" {
		return "GlobalTableAlreadyExistsException"
	}

	return "ReplicaAlreadyExistsException"
}

// streamsErrorTable holds the DynamoDB Streams exceptions: a disabled stream
// answers like a missing one.
func streamsErrorTable() wire.Table[awsjson.Entry] {
	return errorTable().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "ResourceNotFoundException"},
	}})
}

// writeErr maps CloudEmu errors to DynamoDB HTTP error responses.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}

func writeBackupErr(w http.ResponseWriter, err error, notFoundEx string) {
	awsjson.WriteCErr(w, backupErrorTable(notFoundEx), err)
}

func writeGlobalTableErr(w http.ResponseWriter, err error, notFoundEx string) {
	awsjson.WriteCErr(w, globalTableErrorTable(notFoundEx), err)
}

func writeStreamsErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, streamsErrorTable(), err)
}
