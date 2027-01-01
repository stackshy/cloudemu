package appsync

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const keyAPICache = "apiCache"

// apiCacheBody is a Create/UpdateApiCache request.
type apiCacheBody struct {
	Type                     string `json:"type"`
	TTL                      int64  `json:"ttl"`
	APICachingBehavior       string `json:"apiCachingBehavior"`
	TransitEncryptionEnabled bool   `json:"transitEncryptionEnabled"`
	AtRestEncryptionEnabled  bool   `json:"atRestEncryptionEnabled"`
	HealthMetricsConfig      string `json:"healthMetricsConfig"`
}

// serveAPICache routes /v1/apis/{apiId}/ApiCaches[/update].
func (h *Handler) serveAPICache(w http.ResponseWriter, r *http.Request, apiID string, rest []string) {
	switch {
	case len(rest) == 0:
		switch r.Method {
		case http.MethodPost:
			h.writeAPICache(w, r, apiID, false)
		case http.MethodGet:
			out, err := h.as.GetAPICache(r.Context(), apiID)
			h.respondCache(w, out, err)
		case http.MethodDelete:
			h.respondEmpty(w, h.as.DeleteAPICache(r.Context(), apiID))
		default:
			methodNotAllowed(w)
		}
	case len(rest) == 1 && rest[0] == "update" && r.Method == http.MethodPost:
		h.writeAPICache(w, r, apiID, true)
	default:
		notFoundPath(w, r.URL.Path)
	}
}

func (h *Handler) flushAPICache(w http.ResponseWriter, r *http.Request, apiID string) {
	if r.Method != http.MethodDelete {
		methodNotAllowed(w)

		return
	}

	h.respondEmpty(w, h.as.FlushAPICache(r.Context(), apiID))
}

func (h *Handler) writeAPICache(w http.ResponseWriter, r *http.Request, apiID string, update bool) {
	raw, ok := decodeBodyMap(w, r)
	if !ok {
		return
	}

	var body apiCacheBody
	if !unmarshalBody(w, raw, &body) {
		return
	}

	in := &driver.APICacheInput{
		APIID: apiID, Type: body.Type, TTL: body.TTL, APICachingBehavior: body.APICachingBehavior,
		TransitEncryptionEnabled: body.TransitEncryptionEnabled, AtRestEncryptionEnabled: body.AtRestEncryptionEnabled,
		HealthMetricsConfig: body.HealthMetricsConfig,
	}

	var (
		out *driver.APICache
		err error
	)

	if update {
		out, err = h.as.UpdateAPICache(r.Context(), in)
	} else {
		out, err = h.as.CreateAPICache(r.Context(), in)
	}

	h.respondCache(w, out, err)
}

func (*Handler) respondCache(w http.ResponseWriter, c *driver.APICache, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{keyAPICache: map[string]any{
		"ttl": c.TTL, "apiCachingBehavior": c.APICachingBehavior, "transitEncryptionEnabled": c.TransitEncryptionEnabled,
		"atRestEncryptionEnabled": c.AtRestEncryptionEnabled, keyType: c.Type, keyStatus: c.Status,
		"healthMetricsConfig": c.HealthMetricsConfig,
	}})
}

func (*Handler) respondEmpty(w http.ResponseWriter, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{})
}
