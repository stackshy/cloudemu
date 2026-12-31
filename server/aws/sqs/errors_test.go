package sqs

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeMoveTaskErr", func(w http.ResponseWriter, r *http.Request, err error) { writeMoveTaskErr(w, err) })
	codes("writeReceiptErr", func(w http.ResponseWriter, r *http.Request, err error) { writeReceiptErr(w, err) })
	reason("writeErr driver.ErrInvalidMessageContents", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidMessageContents) })
	reason("writeErr driver.ErrMissingMessageGroupID", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrMissingMessageGroupID) })
	reason("writeErr driver.ErrMissingParameter", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrMissingParameter) })
	reason("writeReceiptErr driver.ErrInvalidMessageContents", func(w http.ResponseWriter, r *http.Request) { writeReceiptErr(w, driver.ErrInvalidMessageContents) })
	reason("writeReceiptErr driver.ErrMissingMessageGroupID", func(w http.ResponseWriter, r *http.Request) { writeReceiptErr(w, driver.ErrMissingMessageGroupID) })
	reason("writeReceiptErr driver.ErrMissingParameter", func(w http.ResponseWriter, r *http.Request) { writeReceiptErr(w, driver.ErrMissingParameter) })
	pair("awsjson.WriteError 400 InvalidAttributeName", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidAttributeName", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidAttributeValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidAttributeValue", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidMessageContents", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidMessageContents", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterValue", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 MissingParameter", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MissingParameter", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ReceiptHandleIsInvalid", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ReceiptHandleIsInvalid", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeMoveTaskErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, codeUnknownOperation, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 BatchEntryIdsNotDistinct AWS.SimpleQueueService.BatchEntryIdsNotDistinct;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeBatchIDsNotDistinct, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 BatchRequestTooLong AWS.SimpleQueueService.BatchRequestTooLong;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeBatchRequestTooLong, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 EmptyBatchRequest AWS.SimpleQueueService.EmptyBatchRequest;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeEmptyBatchRequest, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 QueueDoesNotExist AWS.SimpleQueueService.NonExistentQueue;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 QueueNameExists QueueAlreadyExists;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 TooManyEntriesInBatchRequest AWS.SimpleQueueService.TooManyEntriesInBatchRequest;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeTooManyBatchEntries, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorQueryCompat 400 UnsupportedOperation AWS.SimpleQueueService.UnsupportedOperation;Sender", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("writeQueryError 400 Sender InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeQueryErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeQueryError 400 Sender InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeQueryErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeQueryError 400 Sender MalformedQueryString", func(w http.ResponseWriter, r *http.Request) {
		writeQueryErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedQueryString", servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
