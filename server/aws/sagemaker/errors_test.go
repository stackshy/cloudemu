package sagemaker

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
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

	codes("writeDriverError", func(w http.ResponseWriter, r *http.Request, err error) { writeDriverError(w, err) })
	codes("writeNotFoundAsValidation", func(w http.ResponseWriter, r *http.Request, err error) { writeNotFoundAsValidation(w, err) })
	codes("writeRuntimeError", func(w http.ResponseWriter, r *http.Request, err error) { writeRuntimeError(w, err) })
	reason("writeRuntimeError ModelError{}", func(w http.ResponseWriter, r *http.Request) {
		writeRuntimeError(w, &driver.ModelError{Message: servetest.ErrorGoldenMessage})
	})
	pair("awsjson.WriteError 400 ResourceLimitExceeded", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceLimitExceeded", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 SerializationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "SerializationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationError", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationError", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 424 ModelError", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 424, "ModelError", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
