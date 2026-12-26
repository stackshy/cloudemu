package insights

import (
	"context"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

// Test notification states and receiver delivery results.
const (
	notificationComplete = "Complete"
	deliverySucceeded    = "Success"
	deliverySubState     = "Default"

	// notificationRetention is how long a test notification's status stays
	// readable after it was sent.
	notificationRetention = 24 * time.Hour
)

// receiverMechanisms maps a NotificationRequestBody receiver list to the
// mechanism type Azure reports for it.
func receiverMechanisms() map[string]string {
	return map[string]string{
		"emailReceivers":             "Email",
		"smsReceivers":               "Sms",
		"webhookReceivers":           "Webhook",
		"itsmReceivers":              "Itsm",
		"azureAppPushReceivers":      "AzureAppPush",
		"automationRunbookReceivers": "AutomationRunbook",
		"voiceReceivers":             "Voice",
		"logicAppReceivers":          "LogicApp",
		"azureFunctionReceivers":     "AzureFunction",
		"armRoleReceivers":           "ArmRole",
		"eventHubReceivers":          "EventHub",
		"incidentReceivers":          "Incident",
	}
}

// CreateTestNotification records a test notification for an action group from a
// NotificationRequestBody. The run completes at once with every
// receiver reported delivered. alertType is required.
func (m *Mock) CreateTestNotification(
	_ context.Context, actionGroup driver.ResourceRef, body map[string]any,
) (*driver.TestNotification, error) {
	if _, ok := m.resources.Get(refKey(actionGroup)); !ok {
		return nil, notFound(actionGroup)
	}

	if str(body, "alertType") == "" {
		return nil, badRequest("The notification request alertType is required.")
	}

	now := m.opts.Clock.Now().UTC()
	details := receiverDetails(body, now)

	if len(details) == 0 {
		return nil, badRequest("The notification request must name at least one receiver.")
	}

	n := driver.TestNotification{
		ID:            idgen.NumericID(),
		ActionGroupID: actionGroupID(actionGroup),
		State:         notificationComplete,
		CreatedTime:   now,
		CompletedTime: now,
		Details:       details,
	}

	m.purgeNotifications(now)
	m.notifications.Set(n.ID, n)

	out := n.Clone()

	return &out, nil
}

// purgeNotifications drops notifications past their retention.
func (m *Mock) purgeNotifications(now time.Time) {
	for id, n := range m.notifications.All() {
		if now.Sub(n.CreatedTime) > notificationRetention {
			m.notifications.Delete(id)
		}
	}
}

func receiverDetails(body map[string]any, now time.Time) []driver.ActionDetail {
	var out []driver.ActionDetail

	for field, mechanism := range receiverMechanisms() {
		for _, raw := range list(body, field) {
			rcv, _ := raw.(map[string]any)
			out = append(out, driver.ActionDetail{
				MechanismType: mechanism, Name: str(rcv, "name"),
				Status: deliverySucceeded, SubState: deliverySubState, SendTime: now,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].MechanismType != out[j].MechanismType {
			return out[i].MechanismType < out[j].MechanismType
		}

		return out[i].Name < out[j].Name
	})

	return out
}

// GetTestNotification returns a test notification of an action group.
func (m *Mock) GetTestNotification(_ context.Context, actionGroup driver.ResourceRef, id string) (*driver.TestNotification, error) {
	n, ok := m.notifications.Get(id)
	if !ok || m.opts.Clock.Now().Sub(n.CreatedTime) > notificationRetention ||
		!strings.EqualFold(n.ActionGroupID, actionGroupID(actionGroup)) {
		return nil, cerrors.Newf(cerrors.NotFound, "The notification '%s' was not found.", id)
	}

	out := n.Clone()

	return &out, nil
}
