package dataform

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dfdriver "github.com/stackshy/cloudemu/v2/services/dataform/driver"
)

const configSeg = "config"

type configWire struct {
	Name              string `json:"name"`
	DefaultKMSKeyName string `json:"defaultKmsKeyName,omitempty"`
	// InternalMetadata is output only, accepted and dropped.
	InternalMetadata json.RawMessage `json:"internalMetadata,omitempty"`
}

// configLocation reads the project and location of
// "/{v1|v1beta1}/projects/{p}/locations/{l}/config".
func configLocation(urlPath string) (project, location string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	// [version, projects, {p}, locations, {l}, config]
	const length = 6
	if len(parts) != length || (parts[0] != apiV1 && parts[0] != apiV1Beta1) ||
		parts[1] != projectsSeg || parts[3] != locationsSeg || parts[5] != configSeg {
		return "", "", false
	}

	return parts[2], parts[4], true
}

func claimsConfig(r *http.Request) bool {
	_, _, ok := configLocation(r.URL.Path)

	return ok
}

func (h *Handler) serveConfig(w http.ResponseWriter, r *http.Request, project, location string) {
	var (
		cfg *dfdriver.Config
		err error
	)

	switch r.Method {
	case http.MethodGet:
		cfg, err = h.db.GetConfig(r.Context(), project, location)
	case http.MethodPatch:
		var body configWire
		if !decodeBody(w, r, &body) {
			return
		}

		var mask []string
		if raw := r.URL.Query().Get("updateMask"); raw != "" {
			mask = strings.Split(raw, ",")
		}

		cfg, err = h.db.UpdateConfig(r.Context(),
			&dfdriver.Config{Project: project, Location: location, DefaultKMSKeyName: body.DefaultKMSKeyName}, mask)
	default:
		writeMethodNotAllowed(w)
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, configWire{
		Name:              "projects/" + cfg.Project + "/locations/" + cfg.Location + "/" + configSeg,
		DefaultKMSKeyName: cfg.DefaultKMSKeyName,
	})
}
