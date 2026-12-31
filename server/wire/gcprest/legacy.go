package gcprest

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The domains and messages of Cloud Storage JSON API 401 responses.
// https://cloud.google.com/storage/docs/json_api/v1/status-codes#401-unauthorized
const (
	domainGlobal      = "global"
	domainUsageLimits = "usageLimits"

	storageMissingCredentialMsg = "Login Required"
	storageInvalidCredentialMsg = "Invalid Credentials"
	reasonAuthError             = "authError"
	locationTypeHeader          = "header"
	headerAuthorization         = "Authorization"
)

// legacyWriter makes every error written through it use the legacy envelope.
type legacyWriter struct{ http.ResponseWriter }

func (l legacyWriter) Unwrap() http.ResponseWriter { return l.ResponseWriter }

// Legacy returns w for an API older than One Platform, such as Compute and Cloud
// Storage. Its errors have a domain and a reason in errors[0] and no google.rpc
// status. The shared helpers write through w, so they follow it too.
// https://cloud.google.com/storage/docs/json_api/v1/status-codes
func Legacy(w http.ResponseWriter) http.ResponseWriter {
	if _, ok := w.(legacyWriter); ok {
		return w
	}

	return legacyWriter{w}
}

func writeLegacyEntry(w http.ResponseWriter, e Entry, msg string) {
	wire.NoteError(w, e.Reason, msg)
	WriteJSON(w, e.HTTP, errorEnvelope{
		Error: errorBody{
			Code:    e.HTTP,
			Message: msg,
			Errors:  []errorDetail{{Message: msg, Domain: legacyDomain(e.Reason), Reason: e.Reason}},
		},
	})
}

func writeStorageUnauthenticated(w http.ResponseWriter, err error) {
	reason, msg := reasonAuthError, storageInvalidCredentialMsg
	if cerrors.ReasonOf(err) == ReasonAuthRequired {
		reason, msg = ReasonRequired, storageMissingCredentialMsg
	}

	wire.NoteError(w, reason, msg)
	WriteJSON(w, http.StatusUnauthorized, errorEnvelope{
		Error: errorBody{
			Code:    http.StatusUnauthorized,
			Message: msg,
			Errors: []errorDetail{{
				Message: msg, Domain: domainGlobal, Reason: reason,
				LocationType: locationTypeHeader, Location: headerAuthorization,
			}},
		},
	})
}

func legacyDomain(reason string) string {
	switch reason {
	case reasonRateLimit, "userRateLimitExceeded", "quotaExceeded":
		return domainUsageLimits
	default:
		return domainGlobal
	}
}
