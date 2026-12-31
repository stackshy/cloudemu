package kms

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const (
	autokeySeg           = "autokeyConfig"
	effectiveAutokeyVerb = "showEffectiveAutokeyConfig"
)

type autokeyConfigWire struct {
	Name                     string `json:"name,omitempty"`
	KeyProject               string `json:"keyProject,omitempty"`
	KeyProjectResolutionMode string `json:"keyProjectResolutionMode,omitempty"`
	State                    string `json:"state,omitempty"`
}

type effectiveAutokeyWire struct {
	KeyProject               string `json:"keyProject,omitempty"`
	KeyProjectResolutionMode string `json:"keyProjectResolutionMode,omitempty"`
}

// autokeyParent reads "/v1/{projects|folders}/{id}/autokeyConfig" and
// "/v1/{projects|folders}/{id}:showEffectiveAutokeyConfig".
func autokeyParent(urlPath string) (parent string, effective, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < 3 || parts[0] != "v1" || (parts[1] != projectsSeg && parts[1] != "folders") {
		return "", false, false
	}

	if len(parts) == 3 {
		id, found := strings.CutSuffix(parts[2], ":"+effectiveAutokeyVerb)

		return parts[1] + "/" + id, true, found && id != ""
	}

	return parts[1] + "/" + parts[2], false, len(parts) == 4 && parts[3] == autokeySeg
}

func claimsAutokey(r *http.Request) bool {
	_, _, ok := autokeyParent(r.URL.Path)

	return ok
}

func (h *Handler) serveAutokey(w http.ResponseWriter, r *http.Request, parent string, effective bool) {
	var (
		cfg kmsdriver.GCPAutokeyConfig
		err error
	)

	switch {
	case effective && r.Method == http.MethodGet:
		cfg, err = h.kms.EffectiveAutokeyConfig(r.Context(), parent)
	case !effective && r.Method == http.MethodGet:
		cfg, err = h.kms.GetAutokeyConfig(r.Context(), parent)
	case !effective && r.Method == http.MethodPatch:
		var body autokeyConfigWire
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		var mask []string
		if raw := r.URL.Query().Get("updateMask"); raw != "" {
			mask = strings.Split(raw, ",")
		}

		cfg, err = h.kms.UpdateAutokeyConfig(r.Context(), &kmsdriver.GCPAutokeyConfig{
			Parent: parent, KeyProject: body.KeyProject, ResolutionMode: body.KeyProjectResolutionMode,
		}, mask)
	default:
		writeUnsupported(w)
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if effective {
		gcprest.WriteJSON(w, http.StatusOK,
			effectiveAutokeyWire{KeyProject: cfg.KeyProject, KeyProjectResolutionMode: cfg.ResolutionMode})

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, autokeyConfigWire{
		Name: cfg.Parent + "/" + autokeySeg, KeyProject: cfg.KeyProject,
		KeyProjectResolutionMode: cfg.ResolutionMode, State: cfg.State,
	})
}
