package monitor

import (
	"net/http"
	"strings"
	"time"

	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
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
			azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
			return true
		}

		h.createNotifications(w, r, rp)
	case strings.EqualFold(rp.SubResource, subNotificationStatus) && rp.SubResourceName != "":
		if r.Method != http.MethodGet {
			azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
			return true
		}

		h.notificationStatus(w, rp)
	default:
		return false
	}

	return true
}

// createNotifications answers 202 Accepted with a Location to poll, the way
// Action Groups - Create Notifications At Action Group Resource Level does.
func (h *Handler) createNotifications(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	st, _ := lookupType(insightsprov.ProviderInsights, typeActionGroup)
	if _, ok := h.store.Get(rp.Subscription, rp.ResourceGroup, typeActionGroup, rp.ResourceName); !ok {
		writeNotFound(w, rp, st)
		return
	}

	var body map[string]any
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	n, err := h.store.CreateTestNotification(actionGroupID(rp), body)
	if err != nil {
		writeErr(w, err)
		return
	}

	base := "http://" + r.Host
	if r.TLS != nil {
		base = "https://" + r.Host
	}

	agID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, insightsprov.ProviderInsights, typeActionGroup, rp.ResourceName)
	loc := base + agID + "/" + subNotificationStatus + "/" + n.ID

	if v := r.URL.Query().Get("api-version"); v != "" {
		loc += "?api-version=" + v
	}

	w.Header().Set("Location", loc)
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) notificationStatus(w http.ResponseWriter, rp *azurearm.ResourcePath) {
	n, ok := h.store.TestNotificationByID(rp.SubResourceName)
	if !ok || !strings.EqualFold(n.ActionGroupID, actionGroupID(rp)) {
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "The notification '"+rp.SubResourceName+"' was not found.")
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
