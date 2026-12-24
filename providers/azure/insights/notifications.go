package insights

import (
	"sort"
	"strconv"
	"sync/atomic"
	"time"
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

// TestNotification is one test-notification run of an action group, as Action
// Groups - Get Test Notifications reports it.
type TestNotification struct {
	ID            string         `json:"id"`
	ActionGroupID string         `json:"actionGroupId"`
	State         string         `json:"state"`
	CreatedTime   time.Time      `json:"createdTime"`
	CompletedTime time.Time      `json:"completedTime"`
	Details       []ActionDetail `json:"details,omitempty"`
}

// ActionDetail is the delivery result for one receiver.
type ActionDetail struct {
	MechanismType string    `json:"mechanismType"`
	Name          string    `json:"name"`
	Status        string    `json:"status"`
	SubState      string    `json:"subState"`
	SendTime      time.Time `json:"sendTime"`
}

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

//nolint:gochecknoglobals // atomic counter for notification ids
var notificationSeq atomic.Uint64

// CreateTestNotification records a test notification for the action group
// agID from a NotificationRequestBody. The run completes at once with every
// receiver reported delivered. alertType is required.
func (m *Mock) CreateTestNotification(agID string, body map[string]any) (*TestNotification, error) {
	if str(body, "alertType") == "" {
		return nil, badRequest("The notification request alertType is required.")
	}

	now := m.opts.Clock.Now().UTC()
	details := receiverDetails(body, now)

	if len(details) == 0 {
		return nil, badRequest("The notification request must name at least one receiver.")
	}

	n := &TestNotification{
		ID:            strconv.FormatUint(notificationSeq.Add(1)+uint64(now.UnixNano()), 10),
		ActionGroupID: agID,
		State:         notificationComplete,
		CreatedTime:   now,
		CompletedTime: now,
		Details:       details,
	}

	m.purgeNotifications(now)
	m.notifications.Set(n.ID, n)

	return n, nil
}

// purgeNotifications drops notifications past their retention.
func (m *Mock) purgeNotifications(now time.Time) {
	for id, n := range m.notifications.All() {
		if now.Sub(n.CreatedTime) > notificationRetention {
			m.notifications.Delete(id)
		}
	}
}

func receiverDetails(body map[string]any, now time.Time) []ActionDetail {
	var out []ActionDetail

	for field, mechanism := range receiverMechanisms() {
		for _, raw := range list(body, field) {
			rcv, _ := raw.(map[string]any)
			out = append(out, ActionDetail{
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

// TestNotificationByID returns a recorded test notification.
func (m *Mock) TestNotificationByID(id string) (*TestNotification, bool) {
	n, ok := m.notifications.Get(id)
	if !ok || m.opts.Clock.Now().Sub(n.CreatedTime) > notificationRetention {
		return nil, false
	}

	return n, true
}
