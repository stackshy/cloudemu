package dynamodb

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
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

	codes("handleConditionalError", func(w http.ResponseWriter, r *http.Request, err error) {
		handleConditionalError(w, err, "returnValuesOnCondFail")
	})
	codes("writeBackupErr(BackupNotFoundException)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeBackupErr(w, err, "BackupNotFoundException")
	})
	codes("writeBackupErr(TableNotFoundException)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeBackupErr(w, err, "TableNotFoundException")
	})
	codes("writeConditionalResult", func(w http.ResponseWriter, r *http.Request, err error) {
		writeConditionalResult(w, new(writeItemRequest), nil, err)
	})
	codes("writeContributorInsightsErr", func(w http.ResponseWriter, r *http.Request, err error) { writeContributorInsightsErr(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeGlobalTableErr(GlobalTableNotFoundException)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeGlobalTableErr(w, err, "GlobalTableNotFoundException")
	})
	codes("writeGlobalTableErr(TableNotFoundException)", func(w http.ResponseWriter, r *http.Request, err error) {
		writeGlobalTableErr(w, err, "TableNotFoundException")
	})
	codes("writeKinesisErr", func(w http.ResponseWriter, r *http.Request, err error) { writeKinesisErr(w, err) })
	codes("writeStreamsErr", func(w http.ResponseWriter, r *http.Request, err error) { writeStreamsErr(w, err) })
	reason("handleConditionalError ConditionalCheckFailed{}", func(w http.ResponseWriter, r *http.Request) {
		handleConditionalError(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonConditionalCheckFailed, servetest.ErrorGoldenMessage).WithDetails(driver.ReturnedItem{}), "returnValuesOnCondFail")
	})
	reason("writeConditionalResult ConditionalCheckFailed{}", func(w http.ResponseWriter, r *http.Request) {
		writeConditionalResult(w, new(writeItemRequest), nil, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonConditionalCheckFailed, servetest.ErrorGoldenMessage).WithDetails(driver.ReturnedItem{}))
	})
	pair("awsjson.WriteError 400 ExpiredIteratorException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeExpiredIterator, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 IdempotentParameterMismatchException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonIdempotentParameterMismatch, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 PointInTimeRecoveryUnavailableException", func(w http.ResponseWriter, r *http.Request) {
		writeBackupErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), "BackupNotFoundException")
	})
	pair("awsjson.WriteError 400 ReplicaNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeGlobalTableErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), "GlobalTableNotFoundException")
	})
	pair("awsjson.WriteError 400 ResourceInUseException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 TableAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeBackupErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), "BackupNotFoundException")
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalServerError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorFields 400 ConditionalCheckFailedException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteErrorFields(w, errorTable().Reasons[codeConditionalCheckFailed], servetest.ErrorGoldenMessage, nil)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
