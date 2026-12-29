package backup

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// getPlanFromJSON serves GetBackupPlanFromJSON: the request carries a plan
// document as a JSON string.
func (h *Handler) getPlanFromJSON(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		BackupPlanTemplateJSON string `json:"BackupPlanTemplateJson"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	var in *driver.PlanBody

	if req.BackupPlanTemplateJSON != "" {
		body, err := planTemplate(req.BackupPlanTemplateJSON)
		if err != nil {
			writeErr(w, err)

			return
		}

		in = &body
	}

	plan, err := h.backup.GetBackupPlanFromJSON(r.Context(), in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"BackupPlan": toPlanBody(plan)})
}

// planTemplate decodes a plan document.
func planTemplate(raw string) (driver.PlanBody, error) {
	var doc planBodyJSON
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return driver.PlanBody{}, cerrors.New(cerrors.InvalidArgument, "Invalid backup plan template: "+err.Error())
	}

	return fromPlanBody(&doc), nil
}

// exportPlanTemplate serves ExportBackupPlanTemplate: the current version of a
// plan as a document GetBackupPlanFromJSON accepts.
func (h *Handler) exportPlanTemplate(w http.ResponseWriter, r *http.Request, p params) {
	_, version, err := h.backup.GetBackupPlan(r.Context(), p[0], "")
	if err != nil {
		writeErr(w, err)

		return
	}

	doc := toPlanBody(&version.Body)
	for i := range doc.Rules {
		doc.Rules[i].RuleID = ""
	}

	b, err := json.Marshal(doc)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"BackupPlanTemplateJson": string(b)})
}
