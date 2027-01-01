package keyvault

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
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
	codes("writeCertErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCertErr(w, err) })
	codes("writeConfigErr", func(w http.ResponseWriter, r *http.Request, err error) { writeConfigErr(w, err) })
	codes("writeDeletedVaultErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDeletedVaultErr(w, err) })
	codes("writeKeyErr", func(w http.ResponseWriter, r *http.Request, err error) { writeKeyErr(w, err) })
	reason("writeCErr AlreadyExists \"deleted but recoverable\"", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.AlreadyExists, secretsdriver.AzureReasonDeletedButRecoverable, "deleted but recoverable"))
	})
	reason("writeCertErr AlreadyExists \"deleted but recoverable\"", func(w http.ResponseWriter, r *http.Request) {
		writeCertErr(w, cerrors.NewReason(cerrors.AlreadyExists, secretsdriver.AzureReasonDeletedButRecoverable, "deleted but recoverable"))
	})
	reason("writeConfigErr AlreadyExists \"deleted but recoverable\"", func(w http.ResponseWriter, r *http.Request) {
		writeConfigErr(w, cerrors.NewReason(cerrors.AlreadyExists, secretsdriver.AzureReasonDeletedButRecoverable, "deleted but recoverable"))
	})
	reason("writeKeyErr AlreadyExists \"deleted but recoverable\"", func(w http.ResponseWriter, r *http.Request) {
		writeKeyErr(w, cerrors.NewReason(cerrors.AlreadyExists, secretsdriver.AzureReasonDeletedButRecoverable, "deleted but recoverable"))
	})
	pair("azurearm.WriteError 400 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 400 VaultNameNotValid", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonVaultNameNotValid, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 InvalidResourceType", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonConflict, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteError 409 ConflictError", func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonConflictError, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 400 BadParameter", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 401 Unauthorized", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.Unauthenticated, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 403 Forbidden", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 CertificateIssuerNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeIssuerNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 CertificateNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeCertificateNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 ContactsNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeContactsNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 KeyNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeKeyNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 NotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeObjectNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 SecretNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 404 VaultNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeVaultNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 405 BadRequest", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeErr 500 InternalServerError", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("azurearm.WriteDataPlaneError 409 Conflict ObjectIsDeletedButRecoverable", func(w http.ResponseWriter, r *http.Request) {
		e := azurearm.DataPlaneEntry{Status: 409, Code: "Conflict", Inner: "ObjectIsDeletedButRecoverable"}
		azurearm.WriteDataPlaneError(w, e, servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
