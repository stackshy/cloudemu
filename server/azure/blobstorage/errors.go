package blobstorage

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// errorTable holds the Blob Storage codes that differ from the shared ones.
// https://learn.microsoft.com/en-us/rest/api/storageservices/blob-service-error-codes
func errorTable() wire.Table[azurestorage.Entry] {
	return azurestorage.Errors().With(wire.Table[azurestorage.Entry]{Codes: map[cerrors.Code]azurestorage.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "BlobNotFound"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "ContainerAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "Conflict"},
	}})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	azurestorage.WriteError(w, status, code, msg)
}

// writeErr maps CloudEmu canonical errors to Azure Blob HTTP errors.
func writeErr(w http.ResponseWriter, err error) {
	var opErr *storagedriver.BlobOpError
	if errors.As(err, &opErr) {
		writeError(w, opErr.Status, opErr.Code, opErr.Message)
		return
	}

	azurestorage.WriteCErr(w, errorTable(), err)
}
