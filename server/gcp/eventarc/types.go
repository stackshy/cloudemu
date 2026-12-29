package eventarc

import (
	"encoding/json"
	"fmt"
	"hash/fnv"

	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// destinationTargetID is the fixed target id under which a trigger's
// destination is stored on the driver rule.
const destinationTargetID = "destination"

// eventFilterJSON is the Eventarc v1 EventFilter shape.
type eventFilterJSON = ebdriver.EventarcFilter

// destinationJSON is the Eventarc v1 Destination shape. Exactly one of the
// destination kinds is set; networkConfig goes with httpEndpoint.
type destinationJSON = ebdriver.EventarcDestination

// triggerJSON is the Eventarc v1 Trigger resource.
type triggerJSON struct {
	Name                 string            `json:"name,omitempty"`
	EventFilters         []eventFilterJSON `json:"eventFilters,omitempty"`
	ServiceAccount       string            `json:"serviceAccount,omitempty"`
	Destination          *destinationJSON  `json:"destination,omitempty"`
	Transport            *transportJSON    `json:"transport,omitempty"`
	Labels               map[string]string `json:"labels,omitempty"`
	Channel              string            `json:"channel,omitempty"`
	EventDataContentType string            `json:"eventDataContentType,omitempty"`
	RetryPolicy          json.RawMessage   `json:"retryPolicy,omitempty"`
	CreateTime           string            `json:"createTime,omitempty"`
	UpdateTime           string            `json:"updateTime,omitempty"`
	UID                  string            `json:"uid,omitempty"`
	Etag                 string            `json:"etag,omitempty"`
}

// transportJSON is the Eventarc v1 Transport shape: the Pub/Sub topic and
// subscription a trigger is fed through.
type transportJSON struct {
	Pubsub *pubsubTransportJSON `json:"pubsub,omitempty"`
}

type pubsubTransportJSON struct {
	Topic        string `json:"topic,omitempty"`
	Subscription string `json:"subscription,omitempty"`
}

type listTriggersResponse struct {
	Triggers      []triggerJSON `json:"triggers"`
	NextPageToken string        `json:"nextPageToken,omitempty"`
}

// spec returns the fields of the trigger that a caller sets.
func (t *triggerJSON) spec() *ebdriver.EventarcTriggerSpec {
	out := &ebdriver.EventarcTriggerSpec{
		EventFilters: t.EventFilters, ServiceAccount: t.ServiceAccount, Destination: t.Destination, Labels: t.Labels,
		Channel: t.Channel, EventDataContentType: t.EventDataContentType, RetryPolicy: t.RetryPolicy,
	}

	if t.Transport != nil && t.Transport.Pubsub != nil {
		out.Topic = t.Transport.Pubsub.Topic
	}

	return out
}

// triggerResourceName builds the fully-qualified Eventarc trigger name.
func triggerResourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/triggers/" + id
}

// encodeEventPattern serializes a trigger's event filters into the driver rule's
// EventPattern string so getTrigger can reconstruct them. Returns "" when there
// are no filters.
func encodeEventPattern(filters []eventFilterJSON) string {
	if len(filters) == 0 {
		return ""
	}

	b, err := json.Marshal(filters)
	if err != nil {
		return ""
	}

	return string(b)
}

// decodeEventPattern is the inverse of encodeEventPattern.
func decodeEventPattern(pattern string) []eventFilterJSON {
	if pattern == "" {
		return nil
	}

	var filters []eventFilterJSON
	if err := json.Unmarshal([]byte(pattern), &filters); err != nil {
		return nil
	}

	return filters
}

// destinationTarget folds a trigger destination into the single driver Target
// the rule stores. The destination is serialized into the target's Input so it
// round-trips faithfully; the ARN carries a human-readable summary. The provider
// has checked that dest is set.
func destinationTarget(dest *destinationJSON) (ebdriver.Target, error) {
	input, err := json.Marshal(dest)
	if err != nil {
		return ebdriver.Target{}, err
	}

	return ebdriver.Target{
		ID:    destinationTargetID,
		ARN:   ebdriver.EventarcDestinationSummary(dest),
		Input: string(input),
	}, nil
}

// destinationFromTargets reconstructs the trigger destination from the driver
// rule's targets.
func destinationFromTargets(targets []ebdriver.Target) *destinationJSON {
	for i := range targets {
		if targets[i].ID != destinationTargetID || targets[i].Input == "" {
			continue
		}

		var dest destinationJSON
		if err := json.Unmarshal([]byte(targets[i].Input), &dest); err != nil {
			return nil
		}

		return &dest
	}

	return nil
}

// toTriggerJSON converts a driver rule into its Eventarc Trigger element.
func toTriggerJSON(project, location string, rule *ebdriver.Rule) triggerJSON {
	meta := decodeTriggerMeta(rule.Description)

	out := triggerJSON{
		Name:                 triggerResourceName(project, location, rule.Name),
		EventFilters:         decodeEventPattern(rule.EventPattern),
		Destination:          destinationFromTargets(rule.Targets),
		ServiceAccount:       meta.ServiceAccount,
		Labels:               meta.Labels,
		Channel:              meta.Channel,
		EventDataContentType: meta.EventDataContentType,
		RetryPolicy:          meta.RetryPolicy,
		CreateTime:           rule.CreatedAt,
		UpdateTime:           meta.UpdateTime,
		UID:                  meta.UID,
		Etag:                 computeEtag(meta.UID, meta.Revision),
	}

	if out.UpdateTime == "" {
		out.UpdateTime = rule.CreatedAt
	}

	if meta.Topic != "" {
		out.Transport = &transportJSON{Pubsub: &pubsubTransportJSON{Topic: meta.Topic, Subscription: meta.Subscription}}
	}

	return out
}

// computeEtag derives a stable, opaque etag from the trigger's uid and its
// revision, so it changes whenever the trigger is patched.
func computeEtag(uid string, revision int) string {
	if uid == "" {
		return ""
	}

	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s|%d", uid, revision)

	return fmt.Sprintf("%016x", h.Sum64())
}

// triggerMeta holds the Eventarc fields the eventbus Rule can't store natively;
// it is JSON-encoded into the rule's Description.
type triggerMeta struct {
	ServiceAccount       string            `json:"serviceAccount,omitempty"`
	Labels               map[string]string `json:"labels,omitempty"`
	UID                  string            `json:"uid,omitempty"`
	Revision             int               `json:"revision,omitempty"`
	Channel              string            `json:"channel,omitempty"`
	EventDataContentType string            `json:"eventDataContentType,omitempty"`
	RetryPolicy          json.RawMessage   `json:"retryPolicy,omitempty"`
	UpdateTime           string            `json:"updateTime,omitempty"`
	Topic                string            `json:"topic,omitempty"`
	Subscription         string            `json:"subscription,omitempty"`
	// OwnsTopic marks a topic Eventarc created, which goes with the trigger.
	OwnsTopic bool `json:"ownsTopic,omitempty"`
}

func encodeTriggerMeta(m *triggerMeta) string {
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}

	return string(b)
}

func decodeTriggerMeta(s string) triggerMeta {
	var m triggerMeta
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return triggerMeta{}
	}

	return m
}

// providerJSON is the Eventarc v1 Provider resource.
type providerJSON struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"displayName,omitempty"`
	EventTypes  []eventTypeJSON `json:"eventTypes,omitempty"`
}

type eventTypeJSON struct {
	Type                string                   `json:"type"`
	Description         string                   `json:"description,omitempty"`
	FilteringAttributes []filteringAttributeJSON `json:"filteringAttributes,omitempty"`
}

type filteringAttributeJSON struct {
	Attribute            string `json:"attribute"`
	Required             bool   `json:"required,omitempty"`
	PathPatternSupported bool   `json:"pathPatternSupported,omitempty"`
}

func toProviderJSON(base string, p *ebdriver.EventarcProvider) providerJSON {
	out := providerJSON{Name: base + p.ID, DisplayName: p.DisplayName}

	for _, t := range p.EventTypes {
		et := eventTypeJSON{Type: t.Type, Description: t.Description}
		for _, a := range t.Attributes {
			et.FilteringAttributes = append(et.FilteringAttributes, filteringAttributeJSON(a))
		}

		out.EventTypes = append(out.EventTypes, et)
	}

	return out
}
