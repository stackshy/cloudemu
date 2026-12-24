package eventgrid

import (
	"encoding/json"
	"time"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	// cloudEventSchema is the eventDeliverySchema (and topic inputSchema) value
	// for CloudEvents v1.0.
	cloudEventSchema      = "CloudEventSchemaV1_0"
	cloudEventSpecVersion = "1.0"
	// eventGridContentType and cloudEventContentType are the Content-Type
	// headers Event Grid sends with each schema.
	eventGridContentType  = "application/json; charset=utf-8"
	cloudEventContentType = "application/cloudevents+json; charset=utf-8"
)

// renderEventGridBody renders event as the single-element EventGridEvent array
// Event Grid posts to a destination (unbatched delivery). nil on a marshal
// failure.
func renderEventGridBody(event *driver.Event, topic string) []byte {
	payload := deliveryEvent{
		ID:              event.ID,
		Topic:           topic,
		Subject:         event.Subject,
		EventType:       event.DetailType,
		EventTime:       event.Time.UTC().Format(time.RFC3339Nano),
		Data:            eventDataOrEmpty(event.Detail),
		DataVersion:     dataVersionOrDefault(event.DataVersion),
		MetadataVersion: metadataVersion,
	}

	body, err := json.Marshal([]deliveryEvent{payload})
	if err != nil {
		return nil
	}

	return body
}

// CloudEvents attribute names.
const (
	ceID     = "id"
	ceSource = "source"
)

// renderCloudEventBody renders event as one structured-mode CloudEvent, the
// form Event Grid delivers with eventDeliverySchema CloudEventSchemaV1_0. An
// event published in the Event Grid schema is mapped the way Event Grid maps
// it: source is the topic, type the eventType and dataschema the dataVersion.
// Extension attributes ride at the top level. nil on a marshal failure.
func renderCloudEventBody(event *driver.Event, topic string) []byte {
	out := map[string]any{
		"specversion": cloudEventSpecVersion,
		ceID:          event.ID,
		ceSource:      topic,
		"type":        event.DetailType,
		"time":        event.Time.UTC().Format(time.RFC3339Nano),
	}

	if event.Subject != "" {
		out["subject"] = event.Subject
	}

	ce := event.CloudEvent
	if ce == nil {
		out["data"] = eventDataOrEmpty(event.Detail)
		out["dataschema"] = dataVersionOrDefault(event.DataVersion)

		return marshalOrNil(out)
	}

	for k, v := range ce.Extensions {
		out[k] = v
	}

	out[ceSource] = ce.Source

	setIfNotEmpty(out, "datacontenttype", ce.DataContentType)
	setIfNotEmpty(out, "dataschema", ce.DataSchema)

	switch {
	case ce.DataBase64 != "":
		out["data_base64"] = ce.DataBase64
	case event.Detail != "":
		out["data"] = json.RawMessage(event.Detail)
	}

	return marshalOrNil(out)
}

func setIfNotEmpty(m map[string]any, key, value string) {
	if value != "" {
		m[key] = value
	}
}

func marshalOrNil(v any) []byte {
	body, err := json.Marshal(v)
	if err != nil {
		return nil
	}

	return body
}
