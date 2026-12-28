package oauth

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/oauth2"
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

	codes("writeKeyError", func(w http.ResponseWriter, r *http.Request, err error) { writeKeyError(w, err) })
	reason("writeKeyError oauth.ErrAccountDisabled", func(w http.ResponseWriter, r *http.Request) { writeKeyError(w, ErrAccountDisabled) })
	reason("writeKeyError oauth.ErrAccountNotFound", func(w http.ResponseWriter, r *http.Request) { writeKeyError(w, ErrAccountNotFound) })
	pair("writeOAuthError 400 invalid_grant", func(w http.ResponseWriter, r *http.Request) {
		oauth2.WriteError(w, "invalid_grant", servetest.ErrorGoldenMessage)
	})
	pair("writeOAuthError 400 invalid_request", func(w http.ResponseWriter, r *http.Request) {
		oauth2.WriteError(w, "invalid_request", servetest.ErrorGoldenMessage)
	})
	pair("writeOAuthError 400 unsupported_grant_type", func(w http.ResponseWriter, r *http.Request) {
		oauth2.WriteError(w, "unsupported_grant_type", servetest.ErrorGoldenMessage)
	})
	pair("writeOAuthError 401 unauthorized_client", func(w http.ResponseWriter, r *http.Request) {
		oauth2.WriteError(w, "unauthorized_client", servetest.ErrorGoldenMessage)
	})
	pair("writeOAuthError 500 server_error", func(w http.ResponseWriter, r *http.Request) {
		oauth2.WriteError(w, "server_error", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
