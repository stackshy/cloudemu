package eventgrid

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// The validation handshake of a webhook subscription:
// https://learn.microsoft.com/azure/event-grid/end-point-validation-event-grid-events-schema
const (
	eventTypeValidation = "Microsoft.EventGrid.SubscriptionValidationEvent"
	aegValidation       = "SubscriptionValidation"
	aegNotification     = "Notification"
)

type validationData struct {
	ValidationCode string `json:"validationCode"`
}

// sendValidation posts the validation event to a new or changed webhook
// subscription. The subscription does not wait for the echo and works without
// it. A CloudEvents subscription gets none: Azure validates it another way.
func (m *Mock) sendValidation(ruleName, topic string, dest *subscriptionDestination) {
	if dest.EndpointType != endpointTypeWebHook || dest.EndpointURL == "" || dest.DeliverySchema == cloudEventSchema {
		return
	}

	data, err := json.Marshal(validationData{ValidationCode: idgen.UUID()})
	if err != nil {
		return
	}

	body, err := json.Marshal([]deliveryEvent{{
		ID:              idgen.UUID(),
		Topic:           topic,
		EventType:       eventTypeValidation,
		EventTime:       m.opts.Clock.Now().UTC().Format(time.RFC3339Nano),
		Data:            data,
		DataVersion:     "1",
		MetadataVersion: metadataVersion,
	}})
	if err != nil {
		return
	}

	url := dest.EndpointURL
	n := notification{
		topicName: topic, body: body, contentType: eventGridContentType,
		eventType: aegValidation, subscription: subscriptionName(ruleName), dataVersion: "1",
	}

	m.queueWebhook(context.Background(), url, n)
}

// validateSubscription is sendValidation for a subscription kept as ARM
// properties.
func (m *Mock) validateSubscription(name, topic, properties string) {
	dest := parseSubscriptionDestination(properties)
	m.sendValidation(name, topic, &dest)
}

// subscriptionName is the name of an event subscription as Event Grid sends it
// in aeg-subscription-name. A rule key ends with the name.
func subscriptionName(ruleKey string) string {
	return strings.ToUpper(ruleKey[strings.LastIndexAny(ruleKey, "/|")+1:])
}
