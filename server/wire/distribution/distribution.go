// Package distribution writes the errors of the OCI distribution API, the
// registry protocol docker, crane and oras speak.
package distribution

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The error codes of the distribution spec and of the docker registry.
// https://github.com/opencontainers/distribution-spec/blob/main/spec.md#error-codes
const (
	CodeBlobUnknown         = "BLOB_UNKNOWN"
	CodeBlobUploadInvalid   = "BLOB_UPLOAD_INVALID"
	CodeBlobUploadUnknown   = "BLOB_UPLOAD_UNKNOWN"
	CodeDenied              = "DENIED"
	CodeDigestInvalid       = "DIGEST_INVALID"
	CodeManifestBlobUnknown = "MANIFEST_BLOB_UNKNOWN"
	CodeManifestInvalid     = "MANIFEST_INVALID"
	CodeManifestUnknown     = "MANIFEST_UNKNOWN"
	CodeNameUnknown         = "NAME_UNKNOWN"
	CodePaginationInvalid   = "PAGINATION_NUMBER_INVALID"
	CodeSizeInvalid         = "SIZE_INVALID"
	CodeTagInvalid          = "TAG_INVALID"
	CodeTooManyRequests     = "TOOMANYREQUESTS"
	CodeUnauthorized        = "UNAUTHORIZED"
	CodeUnavailable         = "UNAVAILABLE"
	CodeUnknown             = "UNKNOWN"
	CodeUnsupported         = "UNSUPPORTED"
)

// Every registry answer names the API version docker checks.
const (
	headerAPIVersion = "Docker-Distribution-Api-Version"
	apiVersion       = "registry/2.0"
)

// Entry is how a registry answers one error: the HTTP status and the code.
type Entry struct {
	Status int
	Code   string
}

// Errors holds the answers registries share. A registry replaces the ones its
// provider tells apart, such as a missing blob from a missing repository.
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusNotFound, CodeNameUnknown},
		cerrors.AlreadyExists:      {http.StatusConflict, CodeDenied},
		cerrors.InvalidArgument:    {http.StatusBadRequest, CodeManifestInvalid},
		cerrors.FailedPrecondition: {http.StatusConflict, CodeDenied},
		cerrors.PermissionDenied:   {http.StatusForbidden, CodeDenied},
		cerrors.Throttled:          {http.StatusTooManyRequests, CodeTooManyRequests},
		cerrors.Internal:           {http.StatusInternalServerError, CodeUnknown},
		cerrors.Unimplemented:      {http.StatusMethodNotAllowed, CodeUnsupported},
		cerrors.ResourceExhausted:  {http.StatusForbidden, CodeDenied},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, CodeUnavailable},
		cerrors.Unauthenticated:    {http.StatusUnauthorized, CodeUnauthorized},
		cerrors.Aborted:            {http.StatusConflict, CodeUnknown},
	}}
}

type errorEntry struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail,omitempty"`
}

// WriteError writes the {"errors":[...]} envelope of a registry error.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	WriteErrorDetail(w, status, code, msg, nil)
}

// WriteErrorDetail is WriteError with the detail some codes carry, such as the
// digest of a missing blob.
func WriteErrorDetail(w http.ResponseWriter, status int, code, msg string, detail any) {
	wire.NoteError(w, code, msg)

	w.Header().Set(headerAPIVersion, apiVersion)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(map[string][]errorEntry{"errors": {{Code: code, Message: msg, Detail: detail}}})
}

// WriteCErr writes the answer errs holds for err.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteError(w, e.Status, e.Code, cerrors.Message(err))
}
