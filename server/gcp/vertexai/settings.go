package vertexai

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

const (
	cacheConfigSeg     = "cacheConfig"
	ragEngineConfigSeg = "ragEngineConfig"

	nameField = "name"

	// The segment counts of the two settings paths.
	cacheConfigParts     = 4
	ragEngineConfigParts = 6
)

func cacheConfigJSON(c *driver.CacheConfig) map[string]any {
	out := map[string]any{nameField: "projects/" + c.Project + "/" + cacheConfigSeg}
	if c.DisableCache {
		out["disableCache"] = true
	}

	return out
}

func ragEngineConfigJSON(c *driver.RAGEngineConfig) map[string]any {
	return map[string]any{
		nameField:            "projects/" + c.Project + "/locations/" + c.Location + "/" + ragEngineConfigSeg,
		"ragManagedDbConfig": c.ManagedDB,
	}
}

// settingsRoute reads "/{v1|v1beta1}/projects/{p}/cacheConfig" and
// ".../projects/{p}/locations/{l}/ragEngineConfig", whose location it returns.
func settingsRoute(urlPath string) (project, location string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < cacheConfigParts || (parts[0] != "v1" && parts[0] != "v1beta1") || parts[1] != "projects" {
		return "", "", false
	}

	// [version, projects, {p}, cacheConfig]
	if len(parts) == cacheConfigParts {
		return parts[2], "", parts[3] == cacheConfigSeg
	}

	// [version, projects, {p}, locations, {l}, ragEngineConfig]
	if len(parts) == ragEngineConfigParts && parts[3] == locationsSeg && parts[5] == ragEngineConfigSeg {
		return parts[2], parts[4], true
	}

	return "", "", false
}

func claimsSettings(r *http.Request) bool {
	_, _, ok := settingsRoute(r.URL.Path)

	return ok
}

func (h *Handler) serveCacheConfig(w http.ResponseWriter, r *http.Request, project string) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := h.svc.GetCacheConfig(r.Context(), project)
		if err != nil {
			writeCErr(w, err)
			return
		}

		writeJSON(w, cacheConfigJSON(cfg))
	case http.MethodPatch:
		var body struct {
			DisableCache bool `json:"disableCache"`
		}

		if !decode(w, r, &body) {
			return
		}

		cfg, op, err := h.svc.UpdateCacheConfig(r.Context(),
			&driver.CacheConfig{Project: project, DisableCache: body.DisableCache})
		if err != nil {
			writeCErr(w, err)
			return
		}

		writeResourceOp(w, op, cacheConfigJSON(cfg), "CacheConfig")
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveRAGEngineConfig(w http.ResponseWriter, r *http.Request, project, location string) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := h.svc.GetRAGEngineConfig(r.Context(), project, location)
		if err != nil {
			writeCErr(w, err)
			return
		}

		writeJSON(w, ragEngineConfigJSON(cfg))
	case http.MethodPatch:
		var body struct {
			ManagedDB map[string]any `json:"ragManagedDbConfig"`
		}

		if !decode(w, r, &body) {
			return
		}

		cfg, op, err := h.svc.UpdateRAGEngineConfig(r.Context(),
			&driver.RAGEngineConfig{Project: project, Location: location, ManagedDB: body.ManagedDB})
		if err != nil {
			writeCErr(w, err)
			return
		}

		writeResourceOp(w, op, ragEngineConfigJSON(cfg), "RagEngineConfig")
	default:
		methodNotAllowed(w)
	}
}
