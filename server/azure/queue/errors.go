package queue

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

// errorTable holds the Queue Storage codes that differ from the shared ones.
// https://learn.microsoft.com/en-us/rest/api/storageservices/queue-service-error-codes
func errorTable() wire.Table[azurestorage.Entry] {
	return azurestorage.Errors().With(wire.Table[azurestorage.Entry]{Codes: map[cerrors.Code]azurestorage.Entry{
		cerrors.NotFound:      {Status: http.StatusNotFound, Code: "QueueNotFound"},
		cerrors.AlreadyExists: {Status: http.StatusConflict, Code: "QueueAlreadyExists"},
	}})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	azurestorage.WriteError(w, status, code, msg)
}

// writeErr maps CloudEmu canonical errors to Azure Queue HTTP errors.
func writeErr(w http.ResponseWriter, err error) {
	azurestorage.WriteCErr(w, errorTable(), err)
}
