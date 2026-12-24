package eventgrid

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	inputSchemaCloudEvents = "CloudEventSchemaV1_0"
	inputSchemaCustom      = "CustomInputSchema"
)

// eventGridEvent is the EventGridEvent schema a publisher posts.
type eventGridEvent struct {
	ID          string          `json:"id"`
	Topic       string          `json:"topic"`
	Subject     string          `json:"subject"`
	EventType   string          `json:"eventType"`
	EventTime   string          `json:"eventTime"`
	Data        json.RawMessage `json:"data"`
	DataVersion string          `json:"dataVersion"`
}

// Event attribute names shared by the Event Grid and CloudEvents schemas.
const (
	attrID          = "id"
	attrSource      = "source"
	attrSubject     = "subject"
	attrSpecVersion = "specversion"
	attrType        = "type"
)

// decodePublishedEvents decodes a publish body in the topic's input schema and
// converts it to driver events. It returns a message for a 400 when the body is
// not a valid batch in that schema.
func decodePublishedEvents(inputSchema string, body []byte, topic string) (events []ebdriver.Event, problem string) {
	if inputSchema == inputSchemaCloudEvents {
		return decodeCloudEvents(body, topic)
	}

	return decodeEventGridEvents(body, topic, inputSchema != inputSchemaCustom)
}

// decodeEventGridEvents decodes an EventGridEvent array. With strict set (an
// EventGridSchema topic) every event must carry id, subject, eventType and an
// RFC 3339 eventTime.
func decodeEventGridEvents(body []byte, topic string, strict bool) (decoded []ebdriver.Event, problem string) {
	var events []eventGridEvent
	if err := json.Unmarshal(body, &events); err != nil {
		return nil, "The request body is not a JSON array of events in the EventGridSchema: " + err.Error()
	}

	out := make([]ebdriver.Event, 0, len(events))

	for i := range events {
		e := &events[i]

		if strict {
			if msg := missingEventGridField(e, i); msg != "" {
				return nil, msg
			}
		}

		out = append(out, ebdriver.Event{
			ID:          e.ID,
			Source:      topic,
			DetailType:  e.EventType,
			Detail:      string(e.Data),
			Time:        parseEventTime(e.EventTime),
			EventBus:    topic,
			Subject:     e.Subject,
			DataVersion: e.DataVersion,
		})
	}

	return out, ""
}

func missingEventGridField(e *eventGridEvent, i int) string {
	for _, f := range []struct{ name, value string }{
		{attrID, e.ID}, {attrSubject, e.Subject}, {"eventType", e.EventType}, {"eventTime", e.EventTime},
	} {
		if f.value == "" {
			return "Required property '" + f.name + "' was not set on the event at index " + strconv.Itoa(i) + "."
		}
	}

	if _, err := time.Parse(time.RFC3339Nano, e.EventTime); err != nil {
		return "The eventTime of the event at index " + strconv.Itoa(i) + " is not a valid RFC 3339 date-time."
	}

	return ""
}

// cloudEventAttrs are the CloudEvents context attributes with a fixed meaning;
// every other top-level member is an extension attribute.
func cloudEventAttrs() map[string]bool {
	return map[string]bool{
		attrSpecVersion: true, attrID: true, attrSource: true, attrType: true, attrSubject: true, "time": true,
		"datacontenttype": true, "dataschema": true, "data": true, "data_base64": true,
	}
}

// decodeCloudEvents decodes a structured-mode CloudEvent or a batch of them.
// Each needs specversion 1.0, id, source and type.
func decodeCloudEvents(body []byte, topic string) (events []ebdriver.Event, problem string) {
	var raws []map[string]json.RawMessage

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var one map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return nil, "The request body is not a valid CloudEvent: " + err.Error()
		}

		raws = append(raws, one)
	} else if err := json.Unmarshal(trimmed, &raws); err != nil {
		return nil, "The request body is not a CloudEvent or a JSON array of CloudEvents: " + err.Error()
	}

	out := make([]ebdriver.Event, 0, len(raws))

	for i, raw := range raws {
		e, msg := cloudEventToDriver(raw, topic, i)
		if msg != "" {
			return nil, msg
		}

		out = append(out, e)
	}

	return out, ""
}

func cloudEventToDriver(raw map[string]json.RawMessage, topic string, i int) (event ebdriver.Event, problem string) {
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(raw[k], &v)

		return v
	}

	for _, k := range []string{attrSpecVersion, attrID, attrSource, attrType} {
		if str(k) == "" {
			return ebdriver.Event{}, "Required CloudEvents attribute '" + k + "' was not set on the event at index " + strconv.Itoa(i) + "."
		}
	}

	if v := str(attrSpecVersion); v != "1.0" {
		return ebdriver.Event{}, "Unsupported CloudEvents specversion '" + v + "'; Event Grid accepts 1.0."
	}

	attrs := &ebdriver.CloudEventAttributes{
		Source:          str(attrSource),
		DataContentType: str("datacontenttype"),
		DataSchema:      str("dataschema"),
		DataBase64:      str("data_base64"),
	}

	known := cloudEventAttrs()

	for k, v := range raw {
		if known[strings.ToLower(k)] {
			continue
		}

		var val any
		if json.Unmarshal(v, &val) == nil {
			if attrs.Extensions == nil {
				attrs.Extensions = map[string]any{}
			}

			attrs.Extensions[k] = val
		}
	}

	return ebdriver.Event{
		ID:         str(attrID),
		Source:     attrs.Source,
		DetailType: str(attrType),
		Detail:     string(raw["data"]),
		Time:       parseEventTime(str("time")),
		EventBus:   topic,
		Subject:    str(attrSubject),
		CloudEvent: attrs,
	}, ""
}
