package backup

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Frameworks and report plans are deployed as soon as they are created, and
// AWS Config recording is taken to be on for every control.
const (
	deploymentCompleted = "COMPLETED"
	frameworkActive     = "ACTIVE"
)

func (h *Handler) createFramework(w http.ResponseWriter, r *http.Request, _ params) {
	var req struct {
		FrameworkName        string                    `json:"FrameworkName"`
		FrameworkDescription string                    `json:"FrameworkDescription"`
		FrameworkControls    []driver.FrameworkControl `json:"FrameworkControls"`
		IdempotencyToken     string                    `json:"IdempotencyToken"`
		FrameworkTags        map[string]string         `json:"FrameworkTags"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	f, err := h.backup.CreateFramework(r.Context(), &driver.Framework{
		Name: req.FrameworkName, Description: req.FrameworkDescription, Controls: req.FrameworkControls,
		IdempotencyToken: req.IdempotencyToken, Tags: req.FrameworkTags,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{fieldFrameworkName: f.Name, fieldFrameworkArn: f.Arn})
}

func (h *Handler) describeFramework(w http.ResponseWriter, r *http.Request, p params) {
	f, err := h.backup.DescribeFramework(r.Context(), p[0])
	if err != nil {
		writeErr(w, err)

		return
	}

	body := frameworkBody(f)
	delete(body, "NumberOfControls")
	body["FrameworkControls"] = f.Controls
	body["FrameworkStatus"] = frameworkActive
	putString(body, "IdempotencyToken", f.IdempotencyToken)
	writeJSON(w, body)
}

// frameworkBody is an entry of ListFrameworks.
func frameworkBody(f *driver.Framework) map[string]any {
	body := map[string]any{
		fieldFrameworkName:    f.Name,
		fieldFrameworkArn:     f.Arn,
		"NumberOfControls":    len(f.Controls),
		fieldCreationTime:     epochSeconds(f.CreationTime),
		fieldDeploymentStatus: deploymentCompleted,
	}
	putString(body, "FrameworkDescription", f.Description)

	return body
}

func (h *Handler) updateFramework(w http.ResponseWriter, r *http.Request, p params) {
	var req struct {
		FrameworkDescription *string                   `json:"FrameworkDescription"`
		FrameworkControls    []driver.FrameworkControl `json:"FrameworkControls"`
		IdempotencyToken     string                    `json:"IdempotencyToken"`
	}

	if !decodeBody(w, r, &req) {
		return
	}

	f, err := h.backup.UpdateFramework(r.Context(), &driver.UpdateFrameworkInput{
		Name: p[0], Description: req.FrameworkDescription, Controls: req.FrameworkControls, IdempotencyToken: req.IdempotencyToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, map[string]any{fieldFrameworkName: f.Name, fieldFrameworkArn: f.Arn, fieldCreationTime: epochSeconds(f.CreationTime)})
}

func (h *Handler) deleteFramework(w http.ResponseWriter, r *http.Request, p params) {
	if err := h.backup.DeleteFramework(r.Context(), p[0]); err != nil {
		writeErr(w, err)

		return
	}

	writeEmpty(w)
}

func (h *Handler) listFrameworks(w http.ResponseWriter, r *http.Request, _ params) {
	serveList(w, r, keyAuditMaxResults, keyAuditNextToken, func(page driver.Page) (map[string]any, string, error) {
		frameworks, next, err := h.backup.ListFrameworks(r.Context(), page)

		return wireList("Frameworks", frameworks, frameworkBody), next, err
	})
}
