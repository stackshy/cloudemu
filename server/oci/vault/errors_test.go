package vault

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/oci/vault"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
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

	codes("Handler.writeKey", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(vault.KeyInfo), err)
	})
	codes("Handler.writeKeyVersion", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKeyVersion(w, r, new(vault.KeyVersionInfo), err)
	})
	codes("Handler.writeSecretAction", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeSecretAction(w, r, new(vault.SecretInfo), err)
	})
	codes("Handler.writeVault", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeVault(w, r, new(vault.VaultInfo), err)
	})
	codes("writeDriverError", func(w http.ResponseWriter, r *http.Request, err error) { writeDriverError(w, r, err) })
	reason("Handler.writeKey vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeKey(w, r, new(vault.KeyInfo), vault.ErrNoEtagMatch)
	})
	reason("Handler.writeKeyVersion vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeKeyVersion(w, r, new(vault.KeyVersionInfo), vault.ErrNoEtagMatch)
	})
	reason("Handler.writeSecretAction vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeSecretAction(w, r, new(vault.SecretInfo), vault.ErrNoEtagMatch)
	})
	reason("Handler.writeVault vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeVault(w, r, new(vault.VaultInfo), vault.ErrNoEtagMatch)
	})
	reason("writeDriverError vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) { writeDriverError(w, r, vault.ErrNoEtagMatch) })
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w, r) })
	pair("notFound", func(w http.ResponseWriter, r *http.Request) { notFound(w, r) })
	pair("ocirest.WriteError 400 InvalidParameter", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 400, "InvalidParameter", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 404 NotAuthorizedOrNotFound", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 404, "NotAuthorizedOrNotFound", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 412 NoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 412, "NoEtagMatch", servetest.ErrorGoldenMessage)
	})
	pair("ocirest.WriteError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		ocirest.WriteError(w, r, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("rejectDefinedTags", func(w http.ResponseWriter, r *http.Request) { rejectDefinedTags(w, r, nil) })
	pair("rejectUnmodelled", func(w http.ResponseWriter, r *http.Request) { rejectUnmodelled(w, r, "field", false) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
