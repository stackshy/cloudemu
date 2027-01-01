package artifactregistry

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

const (
	vpcscConfigSeg   = "vpcscConfig"
	projectConfigSeg = "projectConfig"
)

type vpcscConfigWire struct {
	Name        string `json:"name,omitempty"`
	VPCSCPolicy string `json:"vpcscPolicy,omitempty"`
}

type platformLogsWire struct {
	LoggingState  string `json:"loggingState,omitempty"`
	SeverityLevel string `json:"severityLevel,omitempty"`
}

type projectConfigWire struct {
	Name         string            `json:"name,omitempty"`
	PlatformLogs *platformLogsWire `json:"platformLogsConfig,omitempty"`
}

const projectsSeg = "projects"

type settingsPath struct{ project, location, setting string }

// settingsRoute reads "/v1/projects/{p}/locations/{l}/{vpcscConfig|projectConfig}".
func settingsRoute(urlPath string) (settingsPath, bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	// [v1, projects, {p}, locations, {l}, setting]
	const length = 6
	if len(parts) != length || parts[0] != "v1" || parts[1] != projectsSeg || parts[3] != locationsSeg ||
		(parts[5] != vpcscConfigSeg && parts[5] != projectConfigSeg) {
		return settingsPath{}, false
	}

	return settingsPath{project: parts[2], location: parts[4], setting: parts[5]}, true
}

func claimsSettings(r *http.Request) bool {
	_, ok := settingsRoute(r.URL.Path)

	return ok
}

func (h *Handler) serveSettings(w http.ResponseWriter, r *http.Request, path settingsPath) {
	store, ok := h.registry.(crdriver.GCPSettings)
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodPatch) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	var (
		out *crdriver.GCPLocationSettings
		err error
	)

	if r.Method == http.MethodGet {
		out, err = store.LocationSettings(r.Context(), path.project, path.location)
	} else if out, ok, err = updateSettings(w, r, store, path); !ok {
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, settingsWire(out, path.setting))
}

// updateSettings applies a PATCH; ok is false when its body was refused.
func updateSettings(
	w http.ResponseWriter, r *http.Request, store crdriver.GCPSettings, path settingsPath,
) (out *crdriver.GCPLocationSettings, ok bool, err error) {
	in := &crdriver.GCPLocationSettings{Project: path.project, Location: path.location}

	var mask []string
	if raw := r.URL.Query().Get("updateMask"); raw != "" {
		mask = strings.Split(raw, ",")
	}

	if path.setting == vpcscConfigSeg {
		var body vpcscConfigWire
		if !gcprest.DecodeJSON(w, r, &body) {
			return nil, false, nil
		}

		in.VPCSCPolicy = body.VPCSCPolicy
		out, err = store.UpdateVPCSCConfig(r.Context(), in, mask)

		return out, true, err
	}

	var body projectConfigWire
	if !gcprest.DecodeJSON(w, r, &body) {
		return nil, false, nil
	}

	if body.PlatformLogs != nil {
		in.LoggingState, in.SeverityLevel = body.PlatformLogs.LoggingState, body.PlatformLogs.SeverityLevel
	}

	out, err = store.UpdateProjectConfig(r.Context(), in, mask)

	return out, true, err
}

func settingsWire(s *crdriver.GCPLocationSettings, setting string) any {
	name := "projects/" + s.Project + "/locations/" + s.Location + "/" + setting
	if setting == vpcscConfigSeg {
		return vpcscConfigWire{Name: name, VPCSCPolicy: s.VPCSCPolicy}
	}

	out := projectConfigWire{Name: name}
	if s.LoggingState != "" || s.SeverityLevel != "" {
		out.PlatformLogs = &platformLogsWire{LoggingState: s.LoggingState, SeverityLevel: s.SeverityLevel}
	}

	return out
}
