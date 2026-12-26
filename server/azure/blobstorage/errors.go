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
	return azurestorage.Errors().With(wire.Table[azurestorage.Entry]{
		Codes: map[cerrors.Code]azurestorage.Entry{
			cerrors.NotFound:           {Status: http.StatusNotFound, Code: "BlobNotFound"},
			cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "ContainerAlreadyExists"},
			cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "Conflict"},
		},
		Reasons: map[string]azurestorage.Entry{
			storagedriver.BlobReasonInvalidBlockList:   {Status: http.StatusBadRequest, Code: "InvalidBlockList"},
			storagedriver.BlobReasonInvalidHeaderValue: {Status: http.StatusBadRequest, Code: "InvalidHeaderValue"},

			storagedriver.BlobReasonBlobArchived:                       {Status: http.StatusConflict, Code: "BlobArchived"},
			storagedriver.BlobReasonBlobImmutableDueToLegalHold:        {Status: http.StatusConflict, Code: "BlobImmutableDueToLegalHold"},
			storagedriver.BlobReasonBlobImmutableDueToPolicy:           {Status: http.StatusConflict, Code: "BlobImmutableDueToPolicy"},
			storagedriver.BlobReasonContainerBeingDeleted:              {Status: http.StatusConflict, Code: "ContainerBeingDeleted"},
			storagedriver.BlobReasonInvalidBlobType:                    {Status: http.StatusConflict, Code: "InvalidBlobType"},
			storagedriver.BlobReasonLeaseAlreadyPresent:                {Status: http.StatusConflict, Code: "LeaseAlreadyPresent"},
			storagedriver.BlobReasonLeaseIDMismatchWithLeaseOperation:  {Status: http.StatusConflict, Code: "LeaseIdMismatchWithLeaseOperation"},
			storagedriver.BlobReasonLeaseIsBreakingAndCannotBeAcquired: {Status: http.StatusConflict, Code: "LeaseIsBreakingAndCannotBeAcquired"},
			storagedriver.BlobReasonLeaseIsBreakingAndCannotBeChanged:  {Status: http.StatusConflict, Code: "LeaseIsBreakingAndCannotBeChanged"},
			storagedriver.BlobReasonLeaseIsBrokenAndCannotBeRenewed:    {Status: http.StatusConflict, Code: "LeaseIsBrokenAndCannotBeRenewed"},
			storagedriver.BlobReasonLeaseNotPresentWithLeaseOperation:  {Status: http.StatusConflict, Code: "LeaseNotPresentWithLeaseOperation"},
			storagedriver.BlobReasonSnapshotsPresent:                   {Status: http.StatusConflict, Code: "SnapshotsPresent"},

			storagedriver.BlobReasonAppendPositionConditionNotMet:         {Status: http.StatusPreconditionFailed, Code: "AppendPositionConditionNotMet"},
			storagedriver.BlobReasonLeaseIDMismatchWithBlobOperation:      {Status: http.StatusPreconditionFailed, Code: "LeaseIdMismatchWithBlobOperation"},
			storagedriver.BlobReasonLeaseIDMismatchWithContainerOperation: {Status: http.StatusPreconditionFailed, Code: "LeaseIdMismatchWithContainerOperation"},
			storagedriver.BlobReasonLeaseIDMissing:                        {Status: http.StatusPreconditionFailed, Code: "LeaseIdMissing"},
			storagedriver.BlobReasonLeaseNotPresentWithBlobOperation:      {Status: http.StatusPreconditionFailed, Code: "LeaseNotPresentWithBlobOperation"},
			storagedriver.BlobReasonLeaseNotPresentWithContainerOperation: {Status: http.StatusPreconditionFailed, Code: "LeaseNotPresentWithContainerOperation"},
			storagedriver.BlobReasonMaxBlobSizeConditionNotMet:            {Status: http.StatusPreconditionFailed, Code: "MaxBlobSizeConditionNotMet"},

			storagedriver.BlobReasonInvalidPageRange: {Status: http.StatusRequestedRangeNotSatisfiable, Code: "InvalidPageRange"},
		},
	})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	azurestorage.WriteError(w, status, code, msg)
}

// writeErr maps CloudEmu canonical errors to Azure Blob HTTP errors.
func writeErr(w http.ResponseWriter, err error) {
	azurestorage.WriteCErr(w, errorTable(), err)
}
