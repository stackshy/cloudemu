package gcprest

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The domains of errors[0] in the legacy envelope.
const (
	domainGlobal      = "global"
	domainUsageLimits = "usageLimits"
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

func legacyDomain(reason string) string {
	switch reason {
	case "rateLimitExceeded", "userRateLimitExceeded", "quotaExceeded":
		return domainUsageLimits
	default:
		return domainGlobal
	}
}
