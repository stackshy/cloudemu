package route53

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

	codes("writeChangeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeChangeErr(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeHealthCheckErr", func(w http.ResponseWriter, r *http.Request, err error) { writeHealthCheckErr(w, err) })
	codes("writeInvalidArgument", func(w http.ResponseWriter, r *http.Request, err error) { writeInvalidArgument(w, err) })
	pair("Handler.WriteAccessDenied", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).WriteAccessDenied(w, r, servetest.ErrorGoldenMessage)
	})
	pair("Handler.writeTagsFailure", func(w http.ResponseWriter, r *http.Request) { new(Handler).writeTagsFailure(w, new(opArgs)) })
	pair("writeError 400 HostedZoneNotEmpty", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "HostedZoneNotEmpty", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidDomainName", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidDomainName", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "InvalidInput", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 LastVPCAssociation", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "LastVPCAssociation", servetest.ErrorGoldenMessage)
	})
	pair("writeError 400 PublicZoneVPCAssociation", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 400, "PublicZoneVPCAssociation", servetest.ErrorGoldenMessage)
	})
	pair("writeError 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 403, "AccessDenied", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 NoSuchHealthCheck", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "NoSuchHealthCheck", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 NoSuchHostedZone", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "NoSuchHostedZone", servetest.ErrorGoldenMessage)
	})
	pair("writeError 404 VPCAssociationNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 404, "VPCAssociationNotFound", servetest.ErrorGoldenMessage)
	})
	pair("writeError 405 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 405, "InvalidInput", servetest.ErrorGoldenMessage)
	})
	pair("writeError 409 HostedZoneAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 409, "HostedZoneAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("writeError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})
	pair("writeError 501 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 501, "InvalidInput", servetest.ErrorGoldenMessage)
	})
	pair("writeError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, 501, "NotImplemented", servetest.ErrorGoldenMessage)
	})
	pair("writeMethodNotAllowed", func(w http.ResponseWriter, r *http.Request) { writeMethodNotAllowed(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
