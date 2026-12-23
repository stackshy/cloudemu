package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func (h *Handler) describeGlobalSettings(w http.ResponseWriter, r *http.Request, _ params) {
	g, err := h.backup.DescribeGlobalSettings(r.Context())
	if err != nil {
		writeErr(w, err)

		return
	}

	body := map[string]any{"GlobalSettings": g.Settings}
	putTime(body, "LastUpdateTime", &g.LastUpdateTime)
	writeJSON(w, body)
}

func (h *Handler) updateGlobalSettings(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		GlobalSettings map[string]string `json:"GlobalSettings"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	if err := h.backup.UpdateGlobalSettings(r.Context(), req.GlobalSettings); err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}

// regionSettingsJSON is both the UpdateRegionSettings request and the
// DescribeRegionSettings response.
type regionSettingsJSON struct {
	OptIn      map[string]bool `json:"ResourceTypeOptInPreference,omitempty"`
	Management map[string]bool `json:"ResourceTypeManagementPreference,omitempty"`
}

func (h *Handler) describeRegionSettings(w http.ResponseWriter, r *http.Request, _ params) {
	s, err := h.backup.DescribeRegionSettings(r.Context())
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, regionSettingsJSON{OptIn: s.OptInPreference, Management: s.ManagementPreference})
}

func (h *Handler) updateRegionSettings(w http.ResponseWriter, r *http.Request, _ params) {
	var req regionSettingsJSON
	if !decodeBody(w, r, &req) {
		return
	}

	err := h.backup.UpdateRegionSettings(r.Context(), &driver.RegionSettings{
		OptInPreference: req.OptIn, ManagementPreference: req.Management,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}
