package rds

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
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
	reason("writeErr driver.ErrInvalidParameterCombination", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidParameterCombination) })
	reason("writeErr NotFound \"DB cluster\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "DB cluster")) })
	reason("writeErr AlreadyExists \"DB cluster\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB cluster"))
	})
	reason("writeErr FailedPrecondition \"DB cluster\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "DB cluster"))
	})
	reason("writeErr NotFound \"DB cluster endpoint\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "DB cluster endpoint"))
	})
	reason("writeErr AlreadyExists \"DB cluster endpoint\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB cluster endpoint"))
	})
	reason("writeErr FailedPrecondition \"DB cluster endpoint\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "DB cluster endpoint"))
	})
	reason("writeErr NotFound \"DB cluster snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "DB cluster snapshot"))
	})
	reason("writeErr AlreadyExists \"DB cluster snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB cluster snapshot"))
	})
	reason("writeErr FailedPrecondition \"DB cluster snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "DB cluster snapshot"))
	})
	reason("writeErr NotFound \"DB instance\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "DB instance"))
	})
	reason("writeErr AlreadyExists \"DB instance\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB instance"))
	})
	reason("writeErr NotFound \"DB proxy\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "DB proxy")) })
	reason("writeErr AlreadyExists \"DB proxy\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB proxy"))
	})
	reason("writeErr NotFound \"DB snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "DB snapshot"))
	})
	reason("writeErr AlreadyExists \"DB snapshot\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "DB snapshot"))
	})
	reason("writeErr NotFound \"IAM role\"", func(w http.ResponseWriter, r *http.Request) { writeErr(w, cerrors.New(cerrors.NotFound, "IAM role")) })
	reason("writeErr AlreadyExists \"IAM role\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "IAM role"))
	})
	reason("writeErr NotFound \"db subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "db subnet group"))
	})
	reason("writeErr AlreadyExists \"db subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "db subnet group"))
	})
	reason("writeErr FailedPrecondition \"db subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "db subnet group"))
	})
	reason("writeErr NotFound \"event subscription\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "event subscription"))
	})
	reason("writeErr AlreadyExists \"event subscription\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "event subscription"))
	})
	reason("writeErr NotFound \"global cluster\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "global cluster"))
	})
	reason("writeErr AlreadyExists \"global cluster\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "global cluster"))
	})
	reason("writeErr NotFound \"option group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "option group"))
	})
	reason("writeErr AlreadyExists \"option group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "option group"))
	})
	reason("writeErr FailedPrecondition \"option group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "option group"))
	})
	reason("writeErr NotFound \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, "parameter group"))
	})
	reason("writeErr AlreadyExists \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, "parameter group"))
	})
	reason("writeErr FailedPrecondition \"parameter group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "parameter group"))
	})
	reason("writeErr FailedPrecondition \"subnet group\"", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, "subnet group"))
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterCombination", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidParameterCombination", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
