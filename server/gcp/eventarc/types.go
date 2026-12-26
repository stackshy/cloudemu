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
type eventFilterJSON struct {
	Attribute string `json:"attribute,omitempty"`
	Operator  string `json:"operator,omitempty"`
	Value     string `json:"value,omitempty"`
}

// cloudRunJSON is the subset of the Eventarc v1 CloudRun destination we
// round-trip.
type cloudRunJSON struct {
	Service string `json:"service,omitempty"`
	Region  string `json:"region,omitempty"`
	Path    string `json:"path,omitempty"`
}

// destinationJSON is the Eventarc v1 Destination shape. Exactly one of the
// destination kinds is set; networkConfig goes with httpEndpoint.
type destinationJSON struct {
	CloudRun      *cloudRunJSON      `json:"cloudRun,omitempty"`
	CloudFunction string             `json:"cloudFunction,omitempty"`
	Workflow      string             `json:"workflow,omitempty"`
	GKE           *gkeJSON           `json:"gke,omitempty"`
	HTTPEndpoint  *httpEndpointJSON  `json:"httpEndpoint,omitempty"`
	NetworkConfig *networkConfigJSON `json:"networkConfig,omitempty"`
}

type gkeJSON struct {
	Cluster   string `json:"cluster,omitempty"`
	Location  string `json:"location,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Service   string `json:"service,omitempty"`
	Path      string `json:"path,omitempty"`
}

type httpEndpointJSON struct {
	URI string `json:"uri,omitempty"`
}

type networkConfigJSON struct {
	NetworkAttachment string `json:"networkAttachment,omitempty"`
}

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

// operationJSON is a google.longrunning.Operation. Eventarc's create and delete
// are async; the mock returns a completed operation immediately with the
// resulting resource in Response (create) or nil (delete).
type operationJSON struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response any             `json:"response,omitempty"`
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
// round-trips faithfully; the ARN carries a human-readable summary. A dest
// with every sub-field empty (no cloudRun/cloudFunction/workflow) is rejected
// the same as a nil one. It names nowhere to route to.
func destinationTarget(dest *destinationJSON) (ebdriver.Target, bool) {
	if dest == nil || destinationSummary(dest) == "" {
		return ebdriver.Target{}, false
	}

	input, err := json.Marshal(dest)
	if err != nil {
		return ebdriver.Target{}, false
	}

	return ebdriver.Target{
		ID:    destinationTargetID,
		ARN:   destinationSummary(dest),
		Input: string(input),
	}, true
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

// destinationSummary is a short human-readable identifier for a destination,
// used as the driver target's ARN.
func destinationSummary(dest *destinationJSON) string {
	switch {
	case dest.CloudRun != nil && dest.CloudRun.Service != "":
		return "cloudRun/" + dest.CloudRun.Service
	case dest.CloudFunction != "":
		return dest.CloudFunction
	case dest.Workflow != "":
		return dest.Workflow
	case dest.GKE != nil && dest.GKE.Service != "":
		return "gke/" + dest.GKE.Service
	case dest.HTTPEndpoint != nil && dest.HTTPEndpoint.URI != "":
		return dest.HTTPEndpoint.URI
	default:
		return ""
	}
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
