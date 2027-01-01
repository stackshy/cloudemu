package cloudids

import (
	"encoding/json"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Vertex AI serves the same /v1/projects/{p}/locations/{l}/endpoints paths.
// When both are mounted, IDS claims only its own traffic and Vertex gets the
// rest, including the 404 for an endpoint nobody owns.

// SetSharedPath turns on the shared endpoints rules. Off (the default), IDS
// claims every endpoints path, as a standalone server must.
func (h *Handler) SetSharedPath() { h.shared = true }

// matchesShared decides an endpoints path when Vertex AI is mounted too.
func (h *Handler) matchesShared(r *http.Request, rt *route) bool {
	if !h.shared || sharedpath.Is(r, sharedpath.IntrusionDetection) {
		return true
	}

	if sharedpath.Yield(r, sharedpath.IntrusionDetection, sharedpath.AIPlatform) {
		return false
	}

	if rt.name != "" {
		return h.db.OwnsEndpoint(rt.project, rt.location, rt.name)
	}

	switch r.Method {
	case http.MethodPost:
		id := r.URL.Query().Get(endpointIDParam)

		// IDS answers 409 for an id it owns.
		return (id != "" && h.db.OwnsEndpoint(rt.project, rt.location, id)) || bodyLooksLikeEndpoint(r)
	case http.MethodGet:
		return h.db.HasEndpoints(rt.project, rt.location)
	default:
		return false
	}
}

// bodyLooksLikeEndpoint reports whether a create body is an IDS Endpoint: it has no
// displayName (which a Vertex Endpoint requires) and one of the fields IDS
// requires, severity or network. The body is restored.
func bodyLooksLikeEndpoint(r *http.Request) bool {
	if r.Body == nil {
		return false
	}

	raw, err := wire.PeekBody(r, maxBodyBytes)

	if err != nil {
		return false
	}

	var probe struct {
		Severity    json.RawMessage `json:"severity"`
		Network     string          `json:"network"`
		DisplayName *string         `json:"displayName"`
	}

	if json.Unmarshal(raw, &probe) != nil {
		return false
	}

	return probe.DisplayName == nil && (len(probe.Severity) > 0 || probe.Network != "")
}
