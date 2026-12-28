package iam

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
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
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeCErr", func(w http.ResponseWriter, r *http.Request, err error) { writeCErr(w, err) })
	codes("writeRoleAssignmentPutErr", func(w http.ResponseWriter, r *http.Request, err error) { writeRoleAssignmentPutErr(w, err) })

	for _, e := range []struct {
		code   cerrors.Code
		reason string
	}{
		{cerrors.InvalidArgument, iamdriver.AzureReasonRoleNotAssignable},
		{cerrors.InvalidArgument, iamdriver.AzureReasonRoleDefinitionNotFound},
		{cerrors.NotFound, iamdriver.AzureReasonRoleDefinitionNotFound},
		{cerrors.PermissionDenied, iamdriver.AzureReasonAssignableScopeInvalid},
		{cerrors.FailedPrecondition, iamdriver.AzureReasonRoleDefinitionInUse},
		{cerrors.FailedPrecondition, iamdriver.AzureReasonRoleDefinitionBuiltIn},
		{cerrors.AlreadyExists, iamdriver.AzureReasonRoleNameTaken},
	} {
		name := "writeCErr " + e.code.String() + " " + e.reason
		add(servetest.ErrorSectionReasons, name, func(w http.ResponseWriter, _ *http.Request) {
			writeCErr(w, cerrors.NewReason(e.code, e.reason, servetest.ErrorGoldenMessage))
		})
	}

	pair("serveDenyAssignments", func(w http.ResponseWriter, r *http.Request) { serveDenyAssignments(w, r, "id") })
	pair("writeARMError 400 InvalidArgument", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 400 InvalidBody", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidBody", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 400 InvalidRoleAssignmentId", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidRoleAssignmentId", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 400 MissingProperty", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MissingProperty", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 400 RoleAssignmentUpdateNotPermitted", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.InvalidArgument, "RoleAssignmentUpdateNotPermitted", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 404 DenyAssignmentNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, "DenyAssignmentNotFound", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 404 RoleAssignmentNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, "RoleAssignmentNotFound", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 409 ResourceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 409 RoleAssignmentExists", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.NewReason(cerrors.AlreadyExists, "RoleAssignmentExists", servetest.ErrorGoldenMessage))
	})
	pair("writeARMError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeCErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
