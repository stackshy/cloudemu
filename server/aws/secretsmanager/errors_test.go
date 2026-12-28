package secretsmanager

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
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
	codes("writeListErr", func(w http.ResponseWriter, r *http.Request, err error) { writeListErr(w, err) })
	reason("writeErr driver.ErrDecryptionFailure", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrDecryptionFailure) })
	reason("writeErr driver.ErrEncryptionFailure", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrEncryptionFailure) })
	reason("writeListErr driver.ErrDecryptionFailure", func(w http.ResponseWriter, r *http.Request) { writeListErr(w, driver.ErrDecryptionFailure) })
	reason("writeListErr driver.ErrEncryptionFailure", func(w http.ResponseWriter, r *http.Request) { writeListErr(w, driver.ErrEncryptionFailure) })
	reason("writeListErr driver.ErrInvalidListInput", func(w http.ResponseWriter, r *http.Request) { writeListErr(w, driver.ErrInvalidListInput) })
	reason("writeListErr driver.ErrInvalidNextToken", func(w http.ResponseWriter, r *http.Request) { writeListErr(w, driver.ErrInvalidNextToken) })
	pair("awsjson.WriteError 400 DecryptionFailure", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "DecryptionFailure", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 EncryptionFailure", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "EncryptionFailure", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidNextTokenException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidNextTokenException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 LimitExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 MalformedPolicyDocumentException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MalformedPolicyDocumentException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 PublicPolicyException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "PublicPolicyException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 InternalServiceError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
