package monitor

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
)

const (
	testNotificationSource  = "Microsoft.Insights/TestNotification"
	testNotificationContext = "Microsoft.Insights/actionGroups"
)

// serveActionGroupChild serves the action group test-notification routes:
// POST .../actionGroups/{ag}/createNotifications and
// GET .../actionGroups/{ag}/notificationStatus/{id}. It reports false for any
// other path so the caller handles it.
func (h *Handler) serveActionGroupChild(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) bool {
	switch {
	case strings.EqualFold(rp.SubResource, subCreateNotifications) && rp.SubResourceName == "":
		if r.Method != http.MethodPost {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return true
		}

		h.createNotifications(w, r, rp)
	case strings.EqualFold(rp.SubResource, subNotificationStatus) && rp.SubResourceName != "":
		if r.Method != http.MethodGet {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return true
		}

		h.notificationStatus(w, r, rp)
	default:
		return false
	}

	return true
}

// createNotifications answers 202 Accepted with a Location to poll, the way
// Action Groups - Create Notifications At Action Group Resource Level does.
func (h *Handler) createNotifications(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	st, _ := lookupType(insightsdriver.ProviderInsights, typeActionGroup)

	var body map[string]any
	if !azurearm.DecodeJSONFor(w, r, &body, func() bool { return h.exists(w, r, rp, st) }) {
		return
	}

	n, err := h.tests.CreateTestNotification(r.Context(), refOf(rp, st), body)
	if err != nil {
		writeResourceErr(w, rp, st, err)
		return
	}

	base := "http://" + r.Host
	if r.TLS != nil {
		base = "https://" + r.Host
	}

	agID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, insightsdriver.ProviderInsights, typeActionGroup, rp.ResourceName)
	loc := base + agID + "/" + subNotificationStatus + "/" + n.ID

	if v := r.URL.Query().Get("api-version"); v != "" {
		loc += "?api-version=" + v
	}

	w.Header().Set("Location", loc)
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) notificationStatus(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	st, _ := lookupType(insightsdriver.ProviderInsights, typeActionGroup)

	n, err := h.tests.GetTestNotification(r.Context(), refOf(rp, st), rp.SubResourceName)
	if err != nil {
		writeErr(w, err)
		return
	}

	details := make([]map[string]any, 0, len(n.Details))
	for _, d := range n.Details {
		details = append(details, map[string]any{
			"MechanismType": d.MechanismType, "Name": d.Name, "Status": d.Status,
			"SubState": d.SubState, "SendTime": d.SendTime.Format(time.RFC3339),
		})
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{
		"context":       map[string]any{"notificationSource": testNotificationSource, "contextType": testNotificationContext},
		"state":         n.State,
		"createdTime":   n.CreatedTime.Format(time.RFC3339),
		"completedTime": n.CompletedTime.Format(time.RFC3339),
		"actionDetails": details,
	})
}
