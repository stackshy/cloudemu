package eks

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// errorsGoldenEKSException stands in for the provider errors that answer
// EKSException, which the test cannot build.
type errorsGoldenEKSException struct {
	code cerrors.Code
	r0   string
	r1   int
}

func (e *errorsGoldenEKSException) Error() string {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage).Error()
}

func (e *errorsGoldenEKSException) Unwrap() error {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage)
}

func (e *errorsGoldenEKSException) EKSException() (string, int) { return e.r0, e.r1 }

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
	reason("writeErr apiError{code=FailedPrecondition exception=InvalidStateException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenEKSException{code: cerrors.FailedPrecondition, r0: "InvalidStateException", r1: 400})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ResourceInUseException status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenEKSException{code: cerrors.FailedPrecondition, r0: "ResourceInUseException", r1: 409})
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("writeError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidRequestException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "InvalidRequestException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ResourceInUseException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ResourceInUseException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 ServerException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "ServerException", servetest.ErrorGoldenMessage)
	})
	pair("writeError 501 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 501, "InvalidRequestException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
