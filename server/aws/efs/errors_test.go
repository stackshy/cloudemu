package efs

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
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
	reason("writeErr ResourceError{Err=NotFound Kind=AccessPoint}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "AccessPoint"}))
	})
	reason("writeErr ResourceError{Err=NotFound Kind=FileSystem}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "FileSystem"}))
	})
	reason("writeErr ResourceError{Err=NotFound Kind=MountTarget}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "MountTarget"}))
	})
	reason("writeErr ResourceError{Err=NotFound Kind=Policy}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "Policy"}))
	})
	reason("writeErr ResourceError{Err=NotFound Kind=Replication}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "Replication"}))
	})
	reason("writeErr ResourceError{Err=AlreadyExists Kind=Conflict}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "Conflict"}))
	})
	reason("writeErr ResourceError{Err=AlreadyExists Kind=FileSystem}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "FileSystem"}))
	})
	reason("writeErr ResourceError{Err=AlreadyExists Kind=MountTarget}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "MountTarget"}))
	})
	reason("writeErr ResourceError{Err=AlreadyExists Kind=Replication}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "Replication"}))
	})
	reason("writeErr ResourceError{Err=InvalidArgument Kind=AvailabilityZone}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "AvailabilityZone"}))
	})
	reason("writeErr ResourceError{Err=InvalidArgument Kind=Validation}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "Validation"}))
	})
	reason("writeErr ResourceError{Err=FailedPrecondition Kind=FileSystem}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "FileSystem"}))
	})
	reason("writeErr ResourceError{Err=FailedPrecondition Kind=FileSystemState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage).WithDetails(driver.ErrorDetails{Kind: "FileSystemState"}))
	})
	pair("methodNotAllowed", func(w http.ResponseWriter, r *http.Request) { methodNotAllowed(w) })
	pair("notFound", func(w http.ResponseWriter, r *http.Request) { notFound(w, "path") })
	pair("writeError 400", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
