package backup

import (
	"encoding/json"
	"net/http"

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

	if req.BackupPlanTemplateJSON == "" {
		writeError(w, http.StatusBadRequest, driver.ExMissingParameter, "BackupPlanTemplateJson is required")

		return
	}

	var doc planBodyJSON
	if err := json.Unmarshal([]byte(req.BackupPlanTemplateJSON), &doc); err != nil {
		writeError(w, http.StatusBadRequest, driver.ExInvalidParameter, "Invalid backup plan template: "+err.Error())

		return
	}

	in := fromPlanBody(&doc)

	plan, err := h.backup.GetBackupPlanFromJSON(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"BackupPlan": toPlanBody(plan)})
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
