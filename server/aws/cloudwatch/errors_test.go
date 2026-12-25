package cloudwatch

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
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("Handler.serveQuery", func(w http.ResponseWriter, r *http.Request, err error) { new(Handler).serveQuery(w, r, "action", err) })
	codes("writeDriverErr", func(w http.ResponseWriter, r *http.Request, err error) { writeDriverErr(w, err) })
	codes("writeMetricStreamDriverErr", func(w http.ResponseWriter, r *http.Request, err error) { writeMetricStreamDriverErr(w, err) })
	codes("writeMetricStreamQueryDriverErr", func(w http.ResponseWriter, r *http.Request, err error) { writeMetricStreamQueryDriverErr(w, err) })
	codes("writeQueryDriverErr", func(w http.ResponseWriter, r *http.Request, err error) { writeQueryDriverErr(w, err) })
	codes("writeTagRouteErr", func(w http.ResponseWriter, r *http.Request, err error) { writeTagRouteErr(w, err) })
	codes("writeTagRouteQueryErr", func(w http.ResponseWriter, r *http.Request, err error) { writeTagRouteQueryErr(w, err) })
	reason("Handler.serveQuery wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("Handler.serveQuery cloudwatch.errTaggingUnsupported", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", errTaggingUnsupported)
	})
	reason("Handler.serveQuery NotFound \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.NotFound, "T"))
	})
	reason("Handler.serveQuery AlreadyExists \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.AlreadyExists, "T"))
	})
	reason("Handler.serveQuery InvalidArgument \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.InvalidArgument, "T"))
	})
	reason("Handler.serveQuery FailedPrecondition \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.FailedPrecondition, "T"))
	})
	reason("Handler.serveQuery PermissionDenied \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.PermissionDenied, "T"))
	})
	reason("Handler.serveQuery Throttled \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Throttled, "T"))
	})
	reason("Handler.serveQuery Internal \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Internal, "T"))
	})
	reason("Handler.serveQuery Unimplemented \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Unimplemented, "T"))
	})
	reason("Handler.serveQuery ResourceExhausted \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.ResourceExhausted, "T"))
	})
	reason("Handler.serveQuery Unavailable \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Unavailable, "T"))
	})
	reason("Handler.serveQuery Unauthenticated \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Unauthenticated, "T"))
	})
	reason("Handler.serveQuery Aborted \"T\"", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).serveQuery(w, r, "action", cerrors.New(cerrors.Aborted, "T"))
	})
	reason("writeDriverErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeDriverErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeDriverErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamDriverErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamDriverErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeMetricStreamQueryDriverErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeMetricStreamQueryDriverErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeQueryDriverErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeQueryDriverErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteErr cloudwatch.errTaggingUnsupported", func(w http.ResponseWriter, r *http.Request) { writeTagRouteErr(w, errTaggingUnsupported) })
	reason("writeTagRouteQueryErr wireError{code=InvalidFormat status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "InvalidFormat", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=InvalidParameterCombination status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "InvalidParameterCombination", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=InvalidParameterInput status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "InvalidParameterInput", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=InvalidParameterValue status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "InvalidParameterValue", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=LimitExceededException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "LimitExceededException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=MissingParameter status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "MissingParameter", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=ResourceNotFound shape=DashboardNotFoundError status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "ResourceNotFound", shape: "DashboardNotFoundError", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=ResourceNotFoundException status=404}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "ResourceNotFoundException", status: 404, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=UnknownOperationException status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "UnknownOperationException", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr wireError{code=ValidationError status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeTagRouteQueryErr(w, &wireError{code: "ValidationError", status: 400, msg: servetest.ErrorGoldenMessage})
	})
	reason("writeTagRouteQueryErr cloudwatch.errTaggingUnsupported", func(w http.ResponseWriter, r *http.Request) { writeTagRouteQueryErr(w, errTaggingUnsupported) })
	pair("jsonWriter.writeError 400 SerializationException SerializationException", func(w http.ResponseWriter, r *http.Request) {
		(&jsonWriter{w: w}).writeError(400, "SerializationException", "SerializationException", servetest.ErrorGoldenMessage)
	})
	pair("jsonWriter.writeError 403 AccessDeniedException AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		(&jsonWriter{w: w}).writeError(403, "AccessDeniedException", "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 400, "InvalidParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 400 InvalidRequest", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 400, "InvalidRequest", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 400 ResourceAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 400, "ResourceAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 400 SerializationException", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 400, "SerializationException", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 400, "UnknownOperationException", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 403 AccessDeniedException", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 403, "AccessDeniedException", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 404 ResourceNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 404, "ResourceNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 404, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("writeCBORError 500 InternalServiceError", func(w http.ResponseWriter, r *http.Request) {
		writeCBORError(w, 500, "InternalServiceError", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 400, "InvalidParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 400 MalformedQueryString", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 400, "MalformedQueryString", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 403, "AccessDenied", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 404 ResourceNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 404, "ResourceNotFoundException", servetest.ErrorGoldenMessage)
	})
	pair("writeQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		writeQueryError(w, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
