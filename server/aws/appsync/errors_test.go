package appsync

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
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

	codes("Handler.respondAssociation", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).respondAssociation(w, new(driver.APIAssociation), err)
	})
	codes("Handler.respondCache", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).respondCache(w, new(driver.APICache), err)
	})
	codes("Handler.respondDomain", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).respondDomain(w, new(driver.DomainName), err)
	})
	codes("Handler.respondEmpty", func(w http.ResponseWriter, r *http.Request, err error) { new(Handler).respondEmpty(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("Handler.respondAssociation APIError{Err=NotFound Exception=NotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondAssociation(w, new(driver.APIAssociation), &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NotFoundException"})
	})
	reason("Handler.respondAssociation APIError{Err=InvalidArgument Exception=ApiKeyValidityOutOfBoundsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondAssociation(w, new(driver.APIAssociation), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ApiKeyValidityOutOfBoundsException"})
	})
	reason("Handler.respondAssociation APIError{Err=InvalidArgument Exception=BadRequestException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondAssociation(w, new(driver.APIAssociation), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "BadRequestException"})
	})
	reason("Handler.respondAssociation APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondAssociation(w, new(driver.APIAssociation), &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConcurrentModificationException"})
	})
	reason("Handler.respondCache APIError{Err=NotFound Exception=NotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondCache(w, new(driver.APICache), &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NotFoundException"})
	})
	reason("Handler.respondCache APIError{Err=InvalidArgument Exception=ApiKeyValidityOutOfBoundsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondCache(w, new(driver.APICache), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ApiKeyValidityOutOfBoundsException"})
	})
	reason("Handler.respondCache APIError{Err=InvalidArgument Exception=BadRequestException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondCache(w, new(driver.APICache), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "BadRequestException"})
	})
	reason("Handler.respondCache APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondCache(w, new(driver.APICache), &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConcurrentModificationException"})
	})
	reason("Handler.respondDomain APIError{Err=NotFound Exception=NotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondDomain(w, new(driver.DomainName), &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NotFoundException"})
	})
	reason("Handler.respondDomain APIError{Err=InvalidArgument Exception=ApiKeyValidityOutOfBoundsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondDomain(w, new(driver.DomainName), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ApiKeyValidityOutOfBoundsException"})
	})
	reason("Handler.respondDomain APIError{Err=InvalidArgument Exception=BadRequestException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondDomain(w, new(driver.DomainName), &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "BadRequestException"})
	})
	reason("Handler.respondDomain APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondDomain(w, new(driver.DomainName), &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConcurrentModificationException"})
	})
	reason("Handler.respondEmpty APIError{Err=NotFound Exception=NotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondEmpty(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NotFoundException"})
	})
	reason("Handler.respondEmpty APIError{Err=InvalidArgument Exception=ApiKeyValidityOutOfBoundsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondEmpty(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ApiKeyValidityOutOfBoundsException"})
	})
	reason("Handler.respondEmpty APIError{Err=InvalidArgument Exception=BadRequestException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondEmpty(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "BadRequestException"})
	})
	reason("Handler.respondEmpty APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).respondEmpty(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConcurrentModificationException"})
	})
	reason("writeErr APIError{Err=NotFound Exception=NotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage), Exception: "NotFoundException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=ApiKeyValidityOutOfBoundsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "ApiKeyValidityOutOfBoundsException"})
	})
	reason("writeErr APIError{Err=InvalidArgument Exception=BadRequestException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage), Exception: "BadRequestException"})
	})
	reason("writeErr APIError{Err=FailedPrecondition Exception=ConcurrentModificationException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &driver.APIError{Err: cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage), Exception: "ConcurrentModificationException"})
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFoundPath", func(w http.ResponseWriter, r *http.Request) { notFoundPath(w, "path") })
	pair("writeError 400 BadRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 NotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 BadRequestException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
