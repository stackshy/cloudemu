package clouddns

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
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

	codes("writeChangeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeChangeErr(w, err) })
	codes("writeNoContent", func(w http.ResponseWriter, r *http.Request, err error) { writeNoContent(w, err) })
	codes("writePolicy", func(w http.ResponseWriter, r *http.Request, err error) { writePolicy(w, new(driver.GCPPolicy), err) })
	codes("writeResponsePolicy", func(w http.ResponseWriter, r *http.Request, err error) {
		writeResponsePolicy(w, new(driver.GCPResponsePolicy), err)
	})
	codes("writeRule", func(w http.ResponseWriter, r *http.Request, err error) {
		writeRule(w, new(driver.GCPResponsePolicyRule), err)
	})
	reason("writeChangeErr CNAMEConflictError{}", func(w http.ResponseWriter, r *http.Request) {
		writeChangeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonCNAMEConflict, "the resource record set at  would have a CNAME alongside another type"))
	})
	reason("writeChangeErr ReasonZoneNotEmpty", func(w http.ResponseWriter, r *http.Request) {
		writeChangeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonZoneNotEmpty, servetest.ErrorGoldenMessage))
	})
	reason("writeChangeErr ReasonDeletionMismatch", func(w http.ResponseWriter, r *http.Request) {
		writeChangeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonDeletionMismatch, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 badRequest", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonBadRequest, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 cnameResourceRecordSetConflict", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErrFrom(w, errorTable(), cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonCNAMEConflict, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 containerNotEmpty", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErrFrom(w, errorTable(), cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonZoneNotEmpty, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 400 invalid", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 412 conditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Aborted, gcprest.ReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	pair("gcprest.WriteError 501 notImplemented", func(w http.ResponseWriter, r *http.Request) {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
