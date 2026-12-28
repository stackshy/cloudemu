package blobstorage

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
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
	reason("Handler.writeBlobErr BlobOpError{Code=AppendPositionConditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonAppendPositionConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=BlobArchived Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobArchived, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=BlobImmutableDueToLegalHold Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToLegalHold, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=BlobImmutableDueToPolicy Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToPolicy, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=ContainerBeingDeleted Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonContainerBeingDeleted, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=InvalidBlobType Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonInvalidBlobType, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=InvalidBlockList Status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidBlockList, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=InvalidHeaderValue Status=400}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidHeaderValue, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=InvalidPageRange Status=416}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidPageRange, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseAlreadyPresent Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseAlreadyPresent, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseIdMismatchWithLeaseOperation Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIDMismatchWithLeaseOperation, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseIdMissing Status=412}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIDMissing, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseIsBreakingAndCannotBeAcquired Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBreakingAndCannotBeAcquired, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseIsBreakingAndCannotBeChanged Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBreakingAndCannotBeChanged, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseIsBrokenAndCannotBeRenewed Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBrokenAndCannotBeRenewed, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=LeaseNotPresentWithLeaseOperation Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseNotPresentWithLeaseOperation, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=MaxBlobSizeConditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonMaxBlobSizeConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeBlobErr BlobOpError{Code=SnapshotsPresent Status=409}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeBlobErr(w, r, "container", cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonSnapshotsPresent, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=AppendPositionConditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonAppendPositionConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=BlobArchived Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobArchived, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=BlobImmutableDueToLegalHold Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToLegalHold, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=BlobImmutableDueToPolicy Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonBlobImmutableDueToPolicy, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=ContainerBeingDeleted Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonContainerBeingDeleted, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=InvalidBlobType Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonInvalidBlobType, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=InvalidBlockList Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidBlockList, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=InvalidHeaderValue Status=400}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidHeaderValue, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=InvalidPageRange Status=416}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, driver.BlobReasonInvalidPageRange, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseAlreadyPresent Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseAlreadyPresent, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseIdMismatchWithLeaseOperation Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIDMismatchWithLeaseOperation, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseIdMissing Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIDMissing, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseIsBreakingAndCannotBeAcquired Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBreakingAndCannotBeAcquired, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseIsBreakingAndCannotBeChanged Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBreakingAndCannotBeChanged, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseIsBrokenAndCannotBeRenewed Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseIsBrokenAndCannotBeRenewed, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=LeaseNotPresentWithLeaseOperation Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonLeaseNotPresentWithLeaseOperation, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=MaxBlobSizeConditionNotMet Status=412}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonMaxBlobSizeConditionNotMet, servetest.ErrorGoldenMessage))
	})
	reason("writeErr BlobOpError{Code=SnapshotsPresent Status=409}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, driver.BlobReasonSnapshotsPresent, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidBlockList", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidBlockList, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidHeaderValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidHeaderValue, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidInput", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidQueryParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidResourceName", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidResourceName, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidUri", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidURI, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 InvalidXmlDocument", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidXMLDocument, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 MissingRequiredHeader", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonMissingRequiredHeader, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 OutOfRangeInput", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeInput, servetest.ErrorGoldenMessage))
	})
	pair("writeError 400 UnsupportedQueryParameter", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonUnsupportedQueryParameter, servetest.ErrorGoldenMessage))
	})
	pair("writeError 403 AuthenticationFailed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unauthenticated, servetest.ErrorGoldenMessage))
	})
	pair("writeError 403 AuthorizationPermissionMismatch", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.PermissionDenied, azurestorage.ReasonAuthorizationPermissionMismatch, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 BlobNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 404 ContainerNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonContainerNotFound, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, servetest.ErrorGoldenMessage))
	})
	pair("writeError 405 UnsupportedHttpVerb", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonUnsupportedHTTPVerb, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 Conflict", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("writeError 409 ContainerAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("writeError 412 ConditionNotMet", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Aborted, servetest.ErrorGoldenMessage))
	})
	pair("writeError 416 InvalidPageRange", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidPageRange, servetest.ErrorGoldenMessage))
	})
	pair("writeError 416 InvalidRange", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidRange, servetest.ErrorGoldenMessage))
	})
	pair("writeError 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeError 501 NotImplemented", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("writeNameError", func(w http.ResponseWriter, r *http.Request) { writeNameError(w, "name") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
