package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func (h *Handler) createReportPlan(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		ReportPlanName        string                        `json:"ReportPlanName"`
		ReportPlanDescription string                        `json:"ReportPlanDescription"`
		ReportDeliveryChannel *driver.ReportDeliveryChannel `json:"ReportDeliveryChannel"`
		ReportSetting         *driver.ReportSetting         `json:"ReportSetting"`
		ReportPlanTags        map[string]string             `json:"ReportPlanTags"`
		IdempotencyToken      string                        `json:"IdempotencyToken"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	plan, err := h.backup.CreateReportPlan(r.Context(), &driver.ReportPlan{
		Name: req.ReportPlanName, Description: req.ReportPlanDescription, DeliveryChannel: req.ReportDeliveryChannel,
		Setting: req.ReportSetting, Tags: req.ReportPlanTags, IdempotencyToken: req.IdempotencyToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeReportPlanSummary(w, plan)
}

func writeReportPlanSummary(w http.ResponseWriter, p *driver.ReportPlan) {
	writeJSON(w, map[string]any{fieldReportPlanName: p.Name, fieldReportPlanArn: p.Arn, fieldCreationTime: epochSeconds(p.CreationTime)})
}

func reportPlanBody(p *driver.ReportPlan) map[string]any {
	body := map[string]any{
		fieldReportPlanName:     p.Name,
		fieldReportPlanArn:      p.Arn,
		"ReportSetting":         p.Setting,
		"ReportDeliveryChannel": p.DeliveryChannel,
		fieldDeploymentStatus:   deploymentCompleted,
		fieldCreationTime:       epochSeconds(p.CreationTime),
	}
	putString(body, "ReportPlanDescription", p.Description)

	return body
}

func (h *Handler) describeReportPlan(w http.ResponseWriter, r *http.Request, p params) {
	plan, err := h.backup.DescribeReportPlan(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{"ReportPlan": reportPlanBody(plan)})
}

func (h *Handler) updateReportPlan(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		ReportPlanDescription *string                       `json:"ReportPlanDescription"`
		ReportDeliveryChannel *driver.ReportDeliveryChannel `json:"ReportDeliveryChannel"`
		ReportSetting         *driver.ReportSetting         `json:"ReportSetting"`
		IdempotencyToken      string                        `json:"IdempotencyToken"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	plan, err := h.backup.UpdateReportPlan(r.Context(), &driver.UpdateReportPlanInput{
		Name: p[0], Description: req.ReportPlanDescription, DeliveryChannel: req.ReportDeliveryChannel,
		Setting: req.ReportSetting, IdempotencyToken: req.IdempotencyToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeReportPlanSummary(w, plan)
}

func (h *Handler) deleteReportPlan(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.DeleteReportPlan(r.Context(), p[0]); err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}

func (h *Handler) listReportPlans(w http.ResponseWriter, r *http.Request, _ params) {
	serveList(w, r, keyAuditMaxResults, keyAuditNextToken, func(page driver.Page) (map[string]any, string, error) {
		plans, next, err := h.backup.ListReportPlans(r.Context(), page)

		return wireList("ReportPlans", plans, reportPlanBody), next, err
	})
}
