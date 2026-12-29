package iam

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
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

	codes("writeCErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCErr(w, err) })
	codes("writeRoleErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRoleErr(w, err) })
	reason("writeRoleErr StaleRevisionError{}", func(w http.ResponseWriter, r *http.Request) { writeRoleErr(w, driver.StaleRevision("role")) })
	pair("writeError 400 FAILED_PRECONDITION", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "FAILED_PRECONDITION", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 INVALID_ARGUMENT", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "INVALID_ARGUMENT", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 invalidArgument", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "invalidArgument", servetest.ErrorGoldenMessage)
	})
	pair("writeError 403 PERMISSION_DENIED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 403, "PERMISSION_DENIED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 NOT_FOUND", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "NOT_FOUND", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "notFound", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 methodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "methodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ABORTED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ABORTED", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 ALREADY_EXISTS", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "ALREADY_EXISTS", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 INTERNAL", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "INTERNAL", servetest.ErrorGoldenMessage)
	})
	pair("writeError 501 UNIMPLEMENTED", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 501, "UNIMPLEMENTED", servetest.ErrorGoldenMessage)
	})
	pair("writePublicKeysNotFound", func(w http.ResponseWriter, r *http.Request) { writePublicKeysNotFound(w) })
	pair("writeTokenDenied", func(w http.ResponseWriter, r *http.Request) {
		writeTokenErr(w, cerrors.New(cerrors.PermissionDenied,
			"Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist)."))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
