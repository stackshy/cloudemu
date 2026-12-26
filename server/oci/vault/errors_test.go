package vault

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	noEtagMatch := cerrors.NewReason(cerrors.FailedPrecondition, driver.OCINoEtagMatch, "no etag match")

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

	codes("Handler.writeKey(CANCEL_KEY_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "CANCEL_KEY_DELETION", "UPDATED")
	})
	codes("Handler.writeKey(CREATE_KEY, CREATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "CREATE_KEY", "CREATED")
	})
	codes("Handler.writeKey(DISABLE_KEY, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "DISABLE_KEY", "UPDATED")
	})
	codes("Handler.writeKey(ENABLE_KEY, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "ENABLE_KEY", "UPDATED")
	})
	codes("Handler.writeKey(SCHEDULE_KEY_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "SCHEDULE_KEY_DELETION", "UPDATED")
	})
	codes("Handler.writeKey(UPDATE_KEY, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), err, "UPDATE_KEY", "UPDATED")
	})
	codes("Handler.writeKeyVersion(CANCEL_KEY_VERSION_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKeyVersion(w, r, new(driver.OCIKeyVersionInfo), err, "CANCEL_KEY_VERSION_DELETION", "UPDATED")
	})
	codes("Handler.writeKeyVersion(CREATE_KEY_VERSION, CREATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKeyVersion(w, r, new(driver.OCIKeyVersionInfo), err, "CREATE_KEY_VERSION", "CREATED")
	})
	codes("Handler.writeKeyVersion(SCHEDULE_KEY_VERSION_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeKeyVersion(w, r, new(driver.OCIKeyVersionInfo), err, "SCHEDULE_KEY_VERSION_DELETION", "UPDATED")
	})
	codes("Handler.writeSecretAction(CANCEL_SECRET_DELETION)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeSecretAction(w, r, new(driver.OCISecretInfo), err, "CANCEL_SECRET_DELETION")
	})
	codes("Handler.writeSecretAction(SCHEDULE_SECRET_DELETION)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeSecretAction(w, r, new(driver.OCISecretInfo), err, "SCHEDULE_SECRET_DELETION")
	})
	codes("Handler.writeVault(CANCEL_VAULT_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeVault(w, r, new(driver.OCIVaultInfo), err, "CANCEL_VAULT_DELETION", "UPDATED")
	})
	codes("Handler.writeVault(CREATE_VAULT, CREATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeVault(w, r, new(driver.OCIVaultInfo), err, "CREATE_VAULT", "CREATED")
	})
	codes("Handler.writeVault(SCHEDULE_VAULT_DELETION, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeVault(w, r, new(driver.OCIVaultInfo), err, "SCHEDULE_VAULT_DELETION", "UPDATED")
	})
	codes("Handler.writeVault(UPDATE_VAULT, UPDATED)", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeVault(w, r, new(driver.OCIVaultInfo), err, "UPDATE_VAULT", "UPDATED")
	})
	codes("writeDriverError", func(w http.ResponseWriter, r *http.Request, err error) { writeDriverError(w, r, err) })
	reason("Handler.writeKey vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeKey(w, r, new(driver.OCIKeyInfo), noEtagMatch, "CANCEL_KEY_DELETION", "UPDATED")
	})
	reason("Handler.writeKeyVersion vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeKeyVersion(w, r, new(driver.OCIKeyVersionInfo), noEtagMatch, "CANCEL_KEY_VERSION_DELETION", "UPDATED")
	})
	reason("Handler.writeSecretAction vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeSecretAction(w, r, new(driver.OCISecretInfo), noEtagMatch, "CANCEL_SECRET_DELETION")
	})
	reason("Handler.writeVault vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeVault(w, r, new(driver.OCIVaultInfo), noEtagMatch, "CANCEL_VAULT_DELETION", "UPDATED")
	})
	reason("writeDriverError vault.ErrNoEtagMatch", func(w http.ResponseWriter, r *http.Request) { writeDriverError(w, r, noEtagMatch) })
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
