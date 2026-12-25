package iam

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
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
	pair("Handler.rejectInvalidAssignableScopes", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).rejectInvalidAssignableScopes(w, "scope", nil)
	})
	pair("serveDenyAssignments", func(w http.ResponseWriter, r *http.Request) { serveDenyAssignments(w, r, "id") })
	pair("writeARMError 400 InvalidArgument", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "InvalidArgument", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 InvalidBody", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "InvalidBody", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 InvalidPath", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "InvalidPath", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 InvalidRoleAssignmentId", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "InvalidRoleAssignmentId", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 MissingProperty", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "MissingProperty", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 RoleAssignmentScopeNotAssignableToRoleDefinition", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "RoleAssignmentScopeNotAssignableToRoleDefinition", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 RoleAssignmentUpdateNotPermitted", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "RoleAssignmentUpdateNotPermitted", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 400 RoleDefinitionDoesNotExist", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 400, "RoleDefinitionDoesNotExist", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 403 LinkedAuthorizationFailed", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 403, "LinkedAuthorizationFailed", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 404 DenyAssignmentNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 404, "DenyAssignmentNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 404 RoleAssignmentNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 404, "RoleAssignmentNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 404 RoleDefinitionDoesNotExist", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 404, "RoleDefinitionDoesNotExist", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 409 ResourceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 409, "ResourceAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 409 RoleAssignmentExists", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 409, "RoleAssignmentExists", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 409 RoleDefinitionHasAssignments", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 409, "RoleDefinitionHasAssignments", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 409 RoleDefinitionUpdateConflict", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 409, "RoleDefinitionUpdateConflict", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 409 RoleDefinitionWithSameNameExists", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 409, "RoleDefinitionWithSameNameExists", servetest.ErrorGoldenMessage)
	})
	pair("writeARMError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeARMError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
