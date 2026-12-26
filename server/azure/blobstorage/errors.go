package blobstorage

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// errorTable holds the Blob Storage codes that differ from the shared ones.
// https://learn.microsoft.com/en-us/rest/api/storageservices/blob-service-error-codes
func errorTable() wire.Table[azurestorage.Entry] {
	reasons := map[string]azurestorage.Entry{}

	for status, names := range map[int][]string{
		http.StatusBadRequest: {
			storagedriver.BlobReasonInvalidBlockList,
			storagedriver.BlobReasonInvalidHeaderValue,
		},
		http.StatusConflict: {
			storagedriver.BlobReasonBlobArchived,
			storagedriver.BlobReasonBlobImmutableDueToLegalHold,
			storagedriver.BlobReasonBlobImmutableDueToPolicy,
			storagedriver.BlobReasonContainerBeingDeleted,
			storagedriver.BlobReasonInvalidBlobType,
			storagedriver.BlobReasonLeaseAlreadyPresent,
			storagedriver.BlobReasonLeaseIDMismatchWithLeaseOperation,
			storagedriver.BlobReasonLeaseIsBreakingAndCannotBeAcquired,
			storagedriver.BlobReasonLeaseIsBreakingAndCannotBeChanged,
			storagedriver.BlobReasonLeaseIsBrokenAndCannotBeRenewed,
			storagedriver.BlobReasonLeaseNotPresentWithLeaseOperation,
			storagedriver.BlobReasonSnapshotsPresent,
		},
		http.StatusPreconditionFailed: {
			storagedriver.BlobReasonAppendPositionConditionNotMet,
			storagedriver.BlobReasonLeaseIDMismatchWithBlobOperation,
			storagedriver.BlobReasonLeaseIDMismatchWithContainerOperation,
			storagedriver.BlobReasonLeaseIDMissing,
			storagedriver.BlobReasonLeaseNotPresentWithBlobOperation,
			storagedriver.BlobReasonLeaseNotPresentWithContainerOperation,
			storagedriver.BlobReasonMaxBlobSizeConditionNotMet,
		},
		http.StatusRequestedRangeNotSatisfiable: {
			storagedriver.BlobReasonInvalidPageRange,
		},
	} {
		for _, name := range names {
			reasons[name] = azurestorage.Entry{Status: status, Code: name}
		}
	}

	return azurestorage.Errors().With(wire.Table[azurestorage.Entry]{
		Codes: map[cerrors.Code]azurestorage.Entry{
			cerrors.NotFound:           {Status: http.StatusNotFound, Code: "BlobNotFound"},
			cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "ContainerAlreadyExists"},
			cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "Conflict"},
		},
		Reasons: reasons,
	})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	azurestorage.WriteError(w, status, code, msg)
}

// writeErr maps CloudEmu canonical errors to Azure Blob HTTP errors.
func writeErr(w http.ResponseWriter, err error) {
	azurestorage.WriteCErr(w, errorTable(), err)
}
