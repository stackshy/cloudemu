package ecs

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// namedError is a driver error that carries a precise ECS exception name.
type namedError struct {
	err       *cerrors.Error
	exception string
}

func (e *namedError) Error() string        { return e.err.Error() }
func (e *namedError) ECSException() string { return e.exception }
func (e *namedError) Unwrap() error        { return e.err }

func TestWriteErr_NewExceptions(t *testing.T) {
	for _, name := range []string{
		"TaskSetNotFoundException", "ServiceNotActiveException", "ServiceDeploymentNotFoundException",
		"ConflictException", "UnsupportedFeatureException", "InvalidParameterException", "ClusterNotFoundException",
	} {
		rec := httptest.NewRecorder()
		writeErr(rec, &namedError{err: cerrors.New(cerrors.NotFound, "boom"), exception: name})

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", name, rec.Code)
		}

		if !strings.Contains(rec.Body.String(), `"`+name+`"`) {
			t.Fatalf("%s: body %s", name, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	writeErr(rec, &namedError{err: cerrors.New(cerrors.Internal, "boom"), exception: "ServerException"})

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("ServerException: status %d, want 500", rec.Code)
	}
}

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// errorsGoldenECSException stands in for the provider errors that answer
// ECSException, which the test cannot build.
type errorsGoldenECSException struct {
	code cerrors.Code
	r0   string
}

func (e *errorsGoldenECSException) Error() string {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage).Error()
}

func (e *errorsGoldenECSException) Unwrap() error {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage)
}

func (e *errorsGoldenECSException) ECSException() string { return e.r0 }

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
	reason("writeErr apiError{code=NotFound exception=ClientException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "ClientException"})
	})
	reason("writeErr apiError{code=NotFound exception=ClusterNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "ClusterNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "InvalidParameterException"})
	})
	reason("writeErr apiError{code=NotFound exception=ServiceDeploymentNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "ServiceDeploymentNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=ServiceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "ServiceNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=TaskSetNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.NotFound, r0: "TaskSetNotFoundException"})
	})
	reason("writeErr apiError{code=AlreadyExists exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.AlreadyExists, r0: "InvalidParameterException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=ClientException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.InvalidArgument, r0: "ClientException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.InvalidArgument, r0: "InvalidParameterException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsContainerInstancesException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "ClusterContainsContainerInstancesException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsServicesException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "ClusterContainsServicesException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsTasksException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "ClusterContainsTasksException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "ConflictException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "InvalidParameterException"})
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ServiceNotActiveException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.FailedPrecondition, r0: "ServiceNotActiveException"})
	})
	reason("writeErr apiError{code=Internal exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.Internal, r0: "InvalidParameterException"})
	})
	reason("writeErr apiError{code=Internal exception=ServerException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECSException{code: cerrors.Internal, r0: "ServerException"})
	})
	pair("awsjson.WriteError 400 ClientException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "ClientException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "InvalidParameterException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 400 UnsupportedFeatureException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 400, "UnsupportedFeatureException", servetest.ErrorGoldenMessage)
	})
	pair("awsjson.WriteError 500 ServerException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteError(w, 500, "ServerException", servetest.ErrorGoldenMessage)
	})
	pair("unsupportedFeature", func(w http.ResponseWriter, r *http.Request) { unsupportedFeature(w, "op") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
