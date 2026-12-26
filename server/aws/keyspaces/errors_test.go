package keyspaces

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	pair("CBORHandler.WriteAccessDenied", func(w http.ResponseWriter, r *http.Request) {
		new(CBORHandler).WriteAccessDenied(w, r, servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ConflictException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ConflictException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 SerializationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "SerializationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 InternalServerException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "InternalServerException", servetest.ErrorGoldenMessage)
	})
	pair("awscbor.WriteError 400 SerializationException", func(w http.ResponseWriter, r *http.Request) {
		awscbor.WriteError(w, 400, "SerializationException", servetest.ErrorGoldenMessage)
	})
	pair("awscbor.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awscbor.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awscbor.WriteError 403 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		awscbor.WriteError(w, 403, "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("awscbor.WriteError 500 InternalServerException", func(w http.ResponseWriter, r *http.Request) {
		awscbor.WriteError(w, 500, "InternalServerException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
