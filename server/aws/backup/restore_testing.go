package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func (h *Handler) createRestoreTestingPlan(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		CreatorRequestID   string            `json:"CreatorRequestId"`
		Tags               map[string]string `json:"Tags"`
		RestoreTestingPlan struct {
			Name               string                                       `json:"RestoreTestingPlanName"`
			ScheduleExpression string                                       `json:"ScheduleExpression"`
			ScheduleTimezone   string                                       `json:"ScheduleExpressionTimezone"`
			StartWindowHours   int32                                        `json:"StartWindowHours"`
			Selection          *driver.RestoreTestingRecoveryPointSelection `json:"RecoveryPointSelection"`
		} `json:"RestoreTestingPlan"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	in := &req.RestoreTestingPlan

	p, err := h.backup.CreateRestoreTestingPlan(r.Context(), &driver.RestoreTestingPlan{
		Name: in.Name, CreatorRequestID: req.CreatorRequestID, ScheduleExpression: in.ScheduleExpression,
		ScheduleTimezone: in.ScheduleTimezone, StartWindowHours: in.StartWindowHours, Selection: in.Selection, Tags: req.Tags,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeStatus(w, http.StatusCreated, map[string]any{
		fieldRestoreTestingPlanName: p.Name, fieldRestoreTestingPlanArn: p.Arn, fieldCreationTime: epochSeconds(p.CreationTime),
	})
}

// testPlanBody is an entry of ListRestoreTestingPlans.
func testPlanBody(p *driver.RestoreTestingPlan) map[string]any {
	body := map[string]any{
		fieldRestoreTestingPlanName: p.Name,
		fieldRestoreTestingPlanArn:  p.Arn,
		"ScheduleExpression":        p.ScheduleExpression,
		"StartWindowHours":          p.StartWindowHours,
		fieldCreationTime:           epochSeconds(p.CreationTime),
		"LastUpdateTime":            epochSeconds(p.LastUpdateTime),
	}
	putString(body, "ScheduleExpressionTimezone", p.ScheduleTimezone)

	return body
}

func (h *Handler) getRestoreTestingPlan(w http.ResponseWriter, r *http.Request, p params) {
	plan, err := h.backup.GetRestoreTestingPlan(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	body := testPlanBody(plan)
	body["RecoveryPointSelection"] = plan.Selection
	putString(body, "CreatorRequestId", plan.CreatorRequestID)
	writeJSON(w, map[string]any{"RestoreTestingPlan": body})
}

func (h *Handler) updateRestoreTestingPlan(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		RestoreTestingPlan struct {
			ScheduleExpression *string                                      `json:"ScheduleExpression"`
			ScheduleTimezone   *string                                      `json:"ScheduleExpressionTimezone"`
			StartWindowHours   *int32                                       `json:"StartWindowHours"`
			Selection          *driver.RestoreTestingRecoveryPointSelection `json:"RecoveryPointSelection"`
		} `json:"RestoreTestingPlan"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	in := &req.RestoreTestingPlan

	plan, err := h.backup.UpdateRestoreTestingPlan(r.Context(), &driver.UpdateRestoreTestingPlanInput{
		Name: p[0], ScheduleExpression: in.ScheduleExpression, ScheduleTimezone: in.ScheduleTimezone,
		StartWindowHours: in.StartWindowHours, Selection: in.Selection,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{
		fieldRestoreTestingPlanName: plan.Name, fieldRestoreTestingPlanArn: plan.Arn,
		fieldCreationTime: epochSeconds(plan.CreationTime), "UpdateTime": epochSeconds(plan.LastUpdateTime),
	})
}

func (h *Handler) deleteRestoreTestingPlan(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.DeleteRestoreTestingPlan(r.Context(), p[0]); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listRestoreTestingPlans(w http.ResponseWriter, r *http.Request, _ params) {
	serveList(w, r, keyAuditMaxResults, keyAuditNextToken, func(page driver.Page) (map[string]any, string, error) {
		plans, next, err := h.backup.ListRestoreTestingPlans(r.Context(), page)

		return wireList("RestoreTestingPlans", plans, testPlanBody), next, err
	})
}

func (h *Handler) createRestoreTestingSelection(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		CreatorRequestID        string `json:"CreatorRequestId"`
		RestoreTestingSelection struct {
			Name                  string                              `json:"RestoreTestingSelectionName"`
			IamRoleArn            string                              `json:"IamRoleArn"`
			ProtectedResourceType string                              `json:"ProtectedResourceType"`
			ProtectedResourceArns []string                            `json:"ProtectedResourceArns"`
			Conditions            *driver.ProtectedResourceConditions `json:"ProtectedResourceConditions"`
			MetadataOverrides     map[string]string                   `json:"RestoreMetadataOverrides"`
			ValidationWindowHours int32                               `json:"ValidationWindowHours"`
		} `json:"RestoreTestingSelection"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	in := &req.RestoreTestingSelection

	s, err := h.backup.CreateRestoreTestingSelection(r.Context(), &driver.RestoreTestingSelection{
		PlanName: p[0], Name: in.Name, CreatorRequestID: req.CreatorRequestID, IamRoleArn: in.IamRoleArn,
		ProtectedResourceType: in.ProtectedResourceType, ProtectedResourceArns: in.ProtectedResourceArns,
		Conditions: in.Conditions, MetadataOverrides: in.MetadataOverrides, ValidationWindowHours: in.ValidationWindowHours,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	h.writeTestSelection(w, r, http.StatusCreated, s, false)
}

// writeTestSelection writes the create or update response, which also names the
// plan's ARN.
func (h *Handler) writeTestSelection(
	w http.ResponseWriter, r *http.Request, status int, s *driver.RestoreTestingSelection, updated bool,
) {
	plan, err := h.backup.GetRestoreTestingPlan(r.Context(), s.PlanName)
	if err != nil {
		writeErr(w, err)

		return
	}

	body := map[string]any{
		fieldRestoreTestingPlanName: s.PlanName, fieldRestoreTestingPlanArn: plan.Arn,
		fieldRestoreTestingSelectionName: s.Name, fieldCreationTime: epochSeconds(s.CreationTime),
	}

	if updated {
		body["UpdateTime"] = epochSeconds(s.LastUpdateTime)
	}

	writeStatus(w, status, body)
}

// testSelectionBody is an entry of ListRestoreTestingSelections.
func testSelectionBody(s *driver.RestoreTestingSelection) map[string]any {
	body := map[string]any{
		fieldRestoreTestingPlanName:      s.PlanName,
		fieldRestoreTestingSelectionName: s.Name,
		fieldIamRoleArn:                  s.IamRoleArn,
		"ProtectedResourceType":          s.ProtectedResourceType,
		fieldCreationTime:                epochSeconds(s.CreationTime),
	}

	if s.ValidationWindowHours != 0 {
		body["ValidationWindowHours"] = s.ValidationWindowHours
	}

	return body
}

func (h *Handler) getRestoreTestingSelection(w http.ResponseWriter, r *http.Request, p params) {
	s, err := h.backup.GetRestoreTestingSelection(r.Context(), p[0], p[1])
	if err != nil {
		writeErr(w, err)

		return
	}

	body := testSelectionBody(s)
	putString(body, "CreatorRequestId", s.CreatorRequestID)

	if s.ProtectedResourceArns != nil {
		body["ProtectedResourceArns"] = s.ProtectedResourceArns
	}

	if s.Conditions != nil {
		body["ProtectedResourceConditions"] = s.Conditions
	}

	if len(s.MetadataOverrides) > 0 {
		body["RestoreMetadataOverrides"] = s.MetadataOverrides
	}

	writeJSON(w, map[string]any{"RestoreTestingSelection": body})
}

func (h *Handler) updateRestoreTestingSelection(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		RestoreTestingSelection struct {
			IamRoleArn            *string                             `json:"IamRoleArn"`
			ProtectedResourceArns []string                            `json:"ProtectedResourceArns"`
			Conditions            *driver.ProtectedResourceConditions `json:"ProtectedResourceConditions"`
			MetadataOverrides     map[string]string                   `json:"RestoreMetadataOverrides"`
			ValidationWindowHours *int32                              `json:"ValidationWindowHours"`
		} `json:"RestoreTestingSelection"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	in := &req.RestoreTestingSelection

	s, err := h.backup.UpdateRestoreTestingSelection(r.Context(), &driver.UpdateRestoreTestingSelectionInput{
		PlanName: p[0], Name: p[1], IamRoleArn: in.IamRoleArn, ProtectedResourceArns: in.ProtectedResourceArns,
		Conditions: in.Conditions, MetadataOverrides: in.MetadataOverrides, ValidationWindowHours: in.ValidationWindowHours,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	h.writeTestSelection(w, r, http.StatusOK, s, true)
}

func (h *Handler) deleteRestoreTestingSelection(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.DeleteRestoreTestingSelection(r.Context(), p[0], p[1]); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listRestoreTestingSelections(w http.ResponseWriter, r *http.Request, p params) {
	serveList(w, r, keyAuditMaxResults, keyAuditNextToken, func(page driver.Page) (map[string]any, string, error) {
		selections, next, err := h.backup.ListRestoreTestingSelections(r.Context(), p[0], page)

		return wireList("RestoreTestingSelections", selections, testSelectionBody), next, err
	})
}
