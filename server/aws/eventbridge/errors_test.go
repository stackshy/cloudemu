package eventbridge

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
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

	codes("writeDestinationState", func(w http.ResponseWriter, r *http.Request, err error) {
		writeDestinationState(w, new(driver.APIDestination), err)
	})
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeDestinationState driver.ErrIllegalStatus", func(w http.ResponseWriter, r *http.Request) {
		writeDestinationState(w, new(driver.APIDestination), driver.ErrIllegalStatus)
	})
	reason("writeDestinationState driver.ErrInvalidEventPattern", func(w http.ResponseWriter, r *http.Request) {
		writeDestinationState(w, new(driver.APIDestination), driver.ErrInvalidEventPattern)
	})
	reason("writeErr driver.ErrIllegalStatus", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrIllegalStatus) })
	reason("writeErr driver.ErrInvalidEventPattern", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidEventPattern) })
	pair("awsjson.WriteError 400 IllegalStatusException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "IllegalStatusException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidEventPatternException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidEventPatternException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidStateException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidStateException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 LimitExceededException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "LimitExceededException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceAlreadyExistsException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
