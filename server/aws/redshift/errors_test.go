package redshift

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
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
	codes("writeEventSubErr", func(w http.ResponseWriter, r *http.Request, err error) { writeEventSubErr(w, err) })
	reason("writeErr InvalidArgument \"IAM role quota\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "IAM role quota"))
	})
	reason("writeErr NotFound \"cluster\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "cluster")) })
	reason("writeErr AlreadyExists \"cluster\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "cluster"))
	})
	reason("writeErr NotFound \"cluster snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "cluster snapshot"))
	})
	reason("writeErr AlreadyExists \"cluster snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "cluster snapshot"))
	})
	reason("writeErr InvalidArgument \"invalid tag\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid tag"))
	})
	reason("writeErr NotFound \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "parameter group"))
	})
	reason("writeErr FailedPrecondition \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "parameter group"))
	})
	reason("writeErr InvalidArgument \"snapshot retention period\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "snapshot retention period"))
	})
	reason("writeErr NotFound \"subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "subnet group"))
	})
	reason("writeErr FailedPrecondition \"subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "subnet group"))
	})
	reason("writeEventSubErr InvalidArgument \"IAM role quota\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.InvalidArgument, "IAM role quota"))
	})
	reason("writeEventSubErr NotFound \"SNS topic\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.NotFound, "SNS topic"))
	})
	reason("writeEventSubErr NotFound \"SNS topic ARN\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.NotFound, "SNS topic ARN"))
	})
	reason("writeEventSubErr InvalidArgument \"SNS topic ARN\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.InvalidArgument, "SNS topic ARN"))
	})
	reason("writeEventSubErr NotFound \"event category\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.NotFound, "event category"))
	})
	reason("writeEventSubErr NotFound \"event severity\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.NotFound, "event severity"))
	})
	reason("writeEventSubErr NotFound \"event source\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.NotFound, "event source"))
	})
	reason("writeEventSubErr InvalidArgument \"invalid tag\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.InvalidArgument, "invalid tag"))
	})
	reason("writeEventSubErr FailedPrecondition \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.FailedPrecondition, "parameter group"))
	})
	reason("writeEventSubErr InvalidArgument \"snapshot retention period\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.InvalidArgument, "snapshot retention period"))
	})
	reason("writeEventSubErr FailedPrecondition \"subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.FailedPrecondition, "subnet group"))
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterCombination", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterCombination", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 SNSInvalidTopic", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryCErr(w, Namespace, eventSubErrorTable(cerrors.New(cerrors.InvalidArgument, "SNS topic ARN")),
			cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 SubscriptionAlreadyExist", func(w http.ResponseWriter, r *http.Request) {
		writeEventSubErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 TagLimitExceededFault", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
