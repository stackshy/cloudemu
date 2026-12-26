package gcs

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/gcsxml"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const reasonConflict = "conflict"

// errorTable holds the answers of the JSON API that differ from the shared ones.
// Cloud Storage refuses to delete a bucket in use with 409, not 412.
// https://cloud.google.com/storage/docs/json_api/v1/status-codes
func errorTable() wire.Table[gcprest.Entry] {
	shared := gcprest.Errors()
	reasons := map[string]gcprest.Entry{}

	for status, names := range map[int][]string{
		http.StatusBadRequest: {
			storagedriver.GCSReasonEncryptedWithCustomerKey,
			storagedriver.GCSReasonNotEncryptedWithCustomerKey,
			storagedriver.GCSReasonCustomerKeyIncorrect,
			storagedriver.GCSReasonKeyAlgorithmInvalid,
			storagedriver.GCSReasonKeyFormatInvalid,
			storagedriver.GCSReasonKeySHA256Invalid,
		},
		shared.Codes[cerrors.PermissionDenied].HTTP: {
			storagedriver.GCSReasonForbidden,
			storagedriver.GCSReasonRetentionPolicyNotMet,
			storagedriver.GCSReasonObjectUnderActiveHold,
		},
		http.StatusConflict: {storagedriver.GCSReasonNotEmpty},
		http.StatusPreconditionFailed: {
			storagedriver.GCSReasonConditionNotMet,
			storagedriver.GCSReasonSoftDeletePolicyNotSet,
			storagedriver.GCSReasonObjectNotSoftDeleted,
		},
	} {
		for _, name := range names {
			reasons[name] = gcprest.Entry{HTTP: status, Reason: name}
		}
	}

	return shared.With(wire.Table[gcprest.Entry]{
		Codes: map[cerrors.Code]gcprest.Entry{
			cerrors.AlreadyExists:      {HTTP: http.StatusConflict, Reason: reasonConflict},
			cerrors.FailedPrecondition: {HTTP: http.StatusConflict, Reason: reasonConflict},
			cerrors.Aborted:            {HTTP: http.StatusConflict, Reason: reasonConflict},
		},
		Reasons: reasons,
	})
}

func writeError(w http.ResponseWriter, status int, reason, msg string) {
	gcprest.WriteError(gcprest.Legacy(w), status, reason, msg)
}

func writeErr(w http.ResponseWriter, err error) {
	e := errorTable().Resolve(err)
	writeError(w, e.HTTP, e.Reason, cerrors.Message(err))
}

// isXMLRequest reports whether r is for the XML API, which serves
// /{bucket}/{object}. Everything else is the JSON API.
func isXMLRequest(r *http.Request) bool { return !strings.HasPrefix(r.URL.Path, jsonAPIPrefix) }

// writeReadError writes an error of an object read, which both APIs serve.
func writeReadError(w http.ResponseWriter, r *http.Request, status int, reason, msg string) {
	if isXMLRequest(r) {
		gcsxml.WriteError(w, status, gcsxml.CodeOf(status), msg)
		return
	}

	writeError(w, status, reason, msg)
}

func writeReadErr(w http.ResponseWriter, r *http.Request, err error) {
	if isXMLRequest(r) {
		gcsxml.WriteCErr(w, err)
		return
	}

	writeErr(w, err)
}
