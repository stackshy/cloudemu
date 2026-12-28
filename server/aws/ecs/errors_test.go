package ecs

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

func TestWriteErr_NewExceptions(t *testing.T) {
	for _, name := range []string{
		"TaskSetNotFoundException", "ServiceNotActiveException", "ServiceDeploymentNotFoundException",
		"ConflictException", "UnsupportedFeatureException", "InvalidParameterException", "ClusterNotFoundException",
	} {
		rec := httptest.NewRecorder()
		writeErr(rec, cerrors.NewReason(cerrors.NotFound, name, "boom"))

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", name, rec.Code)
		}

		if !strings.Contains(rec.Body.String(), `"`+name+`"`) {
			t.Fatalf("%s: body %s", name, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	writeErr(rec, cerrors.NewReason(cerrors.Internal, "ServerException", "boom"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("ServerException: status %d, want 500", rec.Code)
	}
}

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
	reason("writeErr apiError{code=NotFound exception=ClientException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ClientException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=ClusterNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ClusterNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=ServiceDeploymentNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ServiceDeploymentNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=ServiceNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ServiceNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=TaskSetNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "TaskSetNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=AlreadyExists exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=ClientException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ClientException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsContainerInstancesException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ClusterContainsContainerInstancesException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsServicesException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ClusterContainsServicesException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ClusterContainsTasksException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ClusterContainsTasksException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ConflictException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ConflictException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=FailedPrecondition exception=ServiceNotActiveException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "ServiceNotActiveException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=Internal exception=InvalidParameterException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Internal, "InvalidParameterException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=Internal exception=ServerException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Internal, "ServerException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ClientException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnsupportedFeatureException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, "UnsupportedFeatureException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 ServerException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("unsupportedFeature", func(w http.ResponseWriter, r *http.Request) { unsupportedFeature(w, "op") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
