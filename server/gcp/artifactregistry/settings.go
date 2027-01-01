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

// settingsRoute reads "/v1/projects/{p}/locations/{l}/{vpcscConfig|projectConfig}".
func settingsRoute(urlPath string) (project, location, setting string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	// [v1, projects, {p}, locations, {l}, setting]
	const length = 6
	if len(parts) != length || parts[0] != "v1" || parts[1] != "projects" || parts[3] != locationsSeg ||
		(parts[5] != vpcscConfigSeg && parts[5] != projectConfigSeg) {
		return "", "", "", false
	}

	return parts[2], parts[4], parts[5], true
}

func claimsSettings(r *http.Request) bool {
	_, _, _, ok := settingsRoute(r.URL.Path)

	return ok
}

func (h *Handler) serveSettings(w http.ResponseWriter, r *http.Request, project, location, setting string) {
	store, ok := h.registry.(crdriver.GCPSettings)
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodPatch) {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	in := &crdriver.GCPLocationSettings{Project: project, Location: location}

	var mask []string
	if raw := r.URL.Query().Get("updateMask"); raw != "" {
		mask = strings.Split(raw, ",")
	}

	var (
		out *crdriver.GCPLocationSettings
		err error
	)

	switch {
	case r.Method == http.MethodGet:
		out, err = store.LocationSettings(r.Context(), project, location)
	case setting == vpcscConfigSeg:
		var body vpcscConfigWire
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		in.VPCSCPolicy = body.VPCSCPolicy
		out, err = store.UpdateVPCSCConfig(r.Context(), in, mask)
	default:
		var body projectConfigWire
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		if body.PlatformLogs != nil {
			in.LoggingState, in.SeverityLevel = body.PlatformLogs.LoggingState, body.PlatformLogs.SeverityLevel
		}

		out, err = store.UpdateProjectConfig(r.Context(), in, mask)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, settingsWire(out, setting))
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
