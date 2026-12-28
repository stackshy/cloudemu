package kms

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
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
	reason("writeErr APIError{Err=NotFound Exception=CustomKeyStoreNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "CustomKeyStoreNotFoundException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=CloudHsmClusterInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "CloudHsmClusterInUseException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=CustomKeyStoreNameInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "CustomKeyStoreNameInUseException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=XksKeyAlreadyInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "XksKeyAlreadyInUseException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=XksProxyUriEndpointInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "XksProxyUriEndpointInUseException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=XksProxyUriInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "XksProxyUriInUseException"})
	})
	reason("writeErr APIError{Err=AlreadyExists Exception=XksProxyVpcEndpointServiceInUseException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage), Exception: "XksProxyVpcEndpointServiceInUseException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidArnException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidArnException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=InvalidMarkerException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "InvalidMarkerException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=TagException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "TagException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=CustomKeyStoreHasCMKsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "CustomKeyStoreHasCMKsException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=CustomKeyStoreInvalidStateException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "CustomKeyStoreInvalidStateException"})
	})
	reason("writeErr driver.ErrIncorrectKey", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrIncorrectKey) })
	reason("writeErr driver.ErrInvalidCiphertext", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidCiphertext) })
	reason("writeErr driver.ErrInvalidKeyUsage", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrInvalidKeyUsage) })
	reason("writeErr driver.ErrKeyDisabled", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrKeyDisabled) })
	reason("writeErr driver.ErrKeyInvalidState", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrKeyInvalidState) })
	reason("writeErr driver.ErrMacInvalid", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrMacInvalid) })
	reason("writeErr driver.ErrSignatureInvalid", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrSignatureInvalid) })
	reason("writeErr driver.ErrUnsupportedOperation", func(w http.ResponseWriter, r *http.Request) { writeErr(w, driver.ErrUnsupportedOperation) })
	pair("awsjson.WriteError 400 AlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "AlreadyExistsException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 KMSInvalidStateException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "KMSInvalidStateException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 NotFoundException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "NotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 ValidationException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ValidationException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 KMSInternalException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "KMSInternalException", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
