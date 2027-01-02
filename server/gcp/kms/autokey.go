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

	// The segment counts of the two Autokey paths.
	effectiveParts = 3
	autokeyParts   = 4
)

type autokeyConfigWire struct {
	Name                     string `json:"name,omitempty"`
	KeyProject               string `json:"keyProject,omitempty"`
	KeyProjectResolutionMode string `json:"keyProjectResolutionMode,omitempty"`
	State                    string `json:"state,omitempty"`
	Etag                     string `json:"etag,omitempty"`
}

type effectiveAutokeyWire struct {
	KeyProject               string         `json:"keyProject,omitempty"`
	KeyProjectResolutionMode string         `json:"keyProjectResolutionMode,omitempty"`
	Source                   *autokeySource `json:"source,omitempty"`
}

type autokeySource struct {
	Name string `json:"name"`
}

// autokeyParent reads "/v1/{projects|folders}/{id}/autokeyConfig" and
// "/v1/{projects|folders}/{id}:showEffectiveAutokeyConfig".
func autokeyParent(urlPath string) (parent string, effective, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) < effectiveParts || parts[0] != "v1" || (parts[1] != projectsSeg && parts[1] != "folders") {
		return "", false, false
	}

	if len(parts) == effectiveParts {
		id, found := strings.CutSuffix(parts[2], ":"+effectiveAutokeyVerb)

		return parts[1] + "/" + id, true, found && id != ""
	}

	return parts[1] + "/" + parts[2], false, len(parts) == autokeyParts && parts[3] == autokeySeg
}

func claimsAutokey(r *http.Request) bool {
	_, _, ok := autokeyParent(r.URL.Path)

	return ok
}

func (h *Handler) serveAutokey(w http.ResponseWriter, r *http.Request, parent string, effective bool) {
	var (
		cfg kmsdriver.GCPAutokeyConfig
		err error
		ok  bool
	)

	switch {
	case effective && r.Method == http.MethodGet:
		cfg, err = h.kms.EffectiveAutokeyConfig(r.Context(), parent)
	case !effective && r.Method == http.MethodGet:
		cfg, err = h.kms.GetAutokeyConfig(r.Context(), parent)
	case !effective && r.Method == http.MethodPatch:
		if cfg, ok, err = h.patchAutokey(w, r, parent); !ok {
			return
		}
	default:
		writeUnsupported(w)
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeAutokey(w, &cfg, effective)
}

// writeAutokey answers with cfg as a config, or as the effective one of a project.
func writeAutokey(w http.ResponseWriter, cfg *kmsdriver.GCPAutokeyConfig, effective bool) {
	if effective {
		out := effectiveAutokeyWire{KeyProject: cfg.KeyProject, KeyProjectResolutionMode: cfg.ResolutionMode}
		// Only a config someone wrote is a source.
		if cfg.KeyProject != "" || cfg.ResolutionMode != "" {
			out.Source = &autokeySource{Name: cfg.Parent + "/" + autokeySeg}
		}

		gcprest.WriteJSON(w, http.StatusOK, out)

		return
	}

	gcprest.WriteJSON(w, http.StatusOK, autokeyConfigWire{
		Name: cfg.Parent + "/" + autokeySeg, KeyProject: cfg.KeyProject,
		KeyProjectResolutionMode: cfg.ResolutionMode, State: cfg.State, Etag: cfg.Etag,
	})
}

// patchAutokey applies a PATCH; ok is false when its body was refused.
func (h *Handler) patchAutokey(
	w http.ResponseWriter, r *http.Request, parent string,
) (cfg kmsdriver.GCPAutokeyConfig, ok bool, err error) {
	var body autokeyConfigWire
	if !gcprest.DecodeJSON(w, r, &body) {
		return cfg, false, nil
	}

	var mask []string
	if raw := r.URL.Query().Get("updateMask"); raw != "" {
		mask = strings.Split(raw, ",")
	}

	cfg, err = h.kms.UpdateAutokeyConfig(r.Context(), &kmsdriver.GCPAutokeyConfig{
		Parent: parent, KeyProject: body.KeyProject, ResolutionMode: body.KeyProjectResolutionMode, Etag: body.Etag,
	}, mask)

	return cfg, true, err
}
