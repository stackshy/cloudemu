package gcs

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcsxml"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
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
	codes("writePreconditionOrErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writeXMLErr", func(w http.ResponseWriter, r *http.Request, err error) { gcsxml.WriteCErr(w, err) })
	reason("writeXMLErr NoSuchBucket", func(w http.ResponseWriter, r *http.Request) {
		gcsxml.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, driver.GCSReasonNoSuchBucket, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSReasonNotEmpty", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonNotEmpty, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSReasonEncryptedWithCustomerKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonEncryptedWithCustomerKey, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSReasonNotEncryptedWithCustomerKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonNotEncryptedWithCustomerKey, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSReasonCustomerKeyIncorrect", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonCustomerKeyIncorrect, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Cause=FailedPrecondition Reason=conditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Cause=FailedPrecondition Reason=objectNotSoftDeleted Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonObjectNotSoftDeleted, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Cause=FailedPrecondition Reason=softDeletePolicyNotSet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonSoftDeletePolicyNotSet, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Cause=PermissionDenied Reason=forbidden Status=403}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonForbidden, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Reason=customerEncryptionAlgorithmIsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeyAlgorithmInvalid, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Reason=customerEncryptionKeyFormatIsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeyFormatInvalid, servetest.ErrorGoldenMessage))
	})
	reason("writeErr GCSAPIError{Reason=customerEncryptionKeySha256IsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeySHA256Invalid, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSReasonEncryptedWithCustomerKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonEncryptedWithCustomerKey, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSReasonNotEncryptedWithCustomerKey", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonNotEncryptedWithCustomerKey, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSReasonCustomerKeyIncorrect", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonCustomerKeyIncorrect, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Cause=FailedPrecondition Reason=conditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Cause=FailedPrecondition Reason=objectNotSoftDeleted Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonObjectNotSoftDeleted, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Cause=FailedPrecondition Reason=softDeletePolicyNotSet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonSoftDeletePolicyNotSet, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Cause=PermissionDenied Reason=forbidden Status=403}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonForbidden, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Reason=customerEncryptionAlgorithmIsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeyAlgorithmInvalid, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Reason=customerEncryptionKeyFormatIsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeyFormatInvalid, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSAPIError{Reason=customerEncryptionKeySha256IsInvalid Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.GCSReasonKeySHA256Invalid, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSImmutableError{Reason=objectUnderActiveHold}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonObjectUnderActiveHold, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSImmutableError{Reason=retentionPolicyNotMet}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, driver.GCSReasonRetentionPolicyNotMet, servetest.ErrorGoldenMessage))
	})
	reason("writePreconditionOrErr GCSPreconditionError{}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 invalid", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 parseError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, reasonParseError, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 required", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 notFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 methodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 conflict", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 notEmpty", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonNotEmpty, servetest.ErrorGoldenMessage))
	})
	pair("writeError 412 conditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonConditionNotMet, servetest.ErrorGoldenMessage))
	})
	pair("writeError 416 requestedRangeNotSatisfiable", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcsxml.ReasonRange, servetest.ErrorGoldenMessage))
	})
	pair("writeError 500 internalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeError 501 notImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
