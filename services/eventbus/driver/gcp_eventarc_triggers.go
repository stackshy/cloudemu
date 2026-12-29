package driver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// EventarcOperationService is the Service of the operations GCP Eventarc
// records.
const EventarcOperationService = "eventarc"

// EventarcTrigger is the collection of a trigger in an EventarcRef. A trigger
// is a Rule with one target, not an EventarcResource.
const EventarcTrigger = "triggers"

// EventarcTriggers is the optional capability behind the triggers of GCP
// Eventarc. AWS and Azure event buses do not implement it. Each call is the
// last step of the trigger's create, update or delete, so it leaves the
// operation of the whole call.
type EventarcTriggers interface {
	// CreateEventarcTrigger stores a trigger whose name is free on its bus.
	// Of concurrent creates of one name exactly one succeeds; the others get
	// AlreadyExists. Transport runs through lifecycle.Defer, after the name is
	// taken and no lock is held. When it fails the trigger is removed again; a
	// caller that needs the error keeps it in its Transport function and sets
	// the lifecycle.Boundary itself.
	CreateEventarcTrigger(ctx context.Context, cfg *EventarcTriggerConfig) (*Rule, error)
	// PutEventarcTrigger stores a trigger, replacing any previous one, and
	// returns it.
	PutEventarcTrigger(ctx context.Context, w EventarcTriggerWrite) (*Rule, error)
	// DeleteEventarcTrigger removes a trigger and returns it.
	DeleteEventarcTrigger(ctx context.Context, del EventarcTriggerDelete) (*Rule, error)
}

// EventarcTriggerConfig is a new GCP Eventarc trigger, stored as a rule of its
// backing bus.
type EventarcTriggerConfig struct {
	// Ref names the trigger in the operation of the create.
	Ref     EventarcRef
	Rule    RuleConfig
	Targets []Target

	// Transport creates the topic and subscription the trigger's events travel
	// on. Nil creates none.
	Transport func(ctx context.Context) error
}

// EventarcTriggerWrite is one create or update of a trigger.
type EventarcTriggerWrite struct {
	Ref EventarcRef
	// Verb is the operation's verb: "create" or "update".
	Verb string
	// Rule is the trigger with its targets. Its EventBus must exist.
	Rule Rule
	// ValidateOnly returns Rule without storing it.
	ValidateOnly bool
}

// EventarcTriggerDelete is one delete of a trigger.
type EventarcTriggerDelete struct {
	Ref      EventarcRef
	EventBus string
	// ValidateOnly keeps the trigger.
	ValidateOnly bool
}

// EventarcTriggerRules is the optional capability behind the rules of a GCP
// Eventarc trigger. Whether the function, service or workflow a destination
// names exists is not checked here.
type EventarcTriggerRules interface {
	// NewEventarcTrigger checks a new trigger, also that its name is free and its
	// channel exists, and fills in the defaults of t.
	NewEventarcTrigger(ctx context.Context, ref EventarcRef, t *EventarcTriggerSpec) error
	// PatchEventarcTrigger returns cur with the masked fields of change. Only
	// those are checked, so a trigger stored before a rule existed can still be
	// changed. An empty mask means every field that change has.
	PatchEventarcTrigger(ctx context.Context, cur, change *EventarcTriggerSpec, mask []string) (*EventarcTriggerSpec, error)
}

// EventarcTriggerSpec holds the fields of a trigger that a caller sets.
type EventarcTriggerSpec struct {
	EventFilters         []EventarcFilter     `json:"eventFilters,omitempty"`
	ServiceAccount       string               `json:"serviceAccount,omitempty"`
	Destination          *EventarcDestination `json:"destination,omitempty"`
	Labels               map[string]string    `json:"labels,omitempty"`
	Channel              string               `json:"channel,omitempty"`
	EventDataContentType string               `json:"eventDataContentType,omitempty"`
	RetryPolicy          json.RawMessage      `json:"retryPolicy,omitempty"`
	// Topic is the Pub/Sub topic of a messagePublished trigger. Eventarc creates
	// one when it is empty. It cannot be changed.
	Topic string `json:"-"`
}

// EventarcFilter is one of the filters an event has to match.
type EventarcFilter struct {
	Attribute string `json:"attribute,omitempty"`
	Operator  string `json:"operator,omitempty"`
	Value     string `json:"value,omitempty"`
}

// EventarcDestination is where a trigger sends its events. Exactly one of the
// kinds is set; NetworkConfig goes with HTTPEndpoint.
type EventarcDestination struct {
	CloudRun      *EventarcCloudRun      `json:"cloudRun,omitempty"`
	CloudFunction string                 `json:"cloudFunction,omitempty"`
	Workflow      string                 `json:"workflow,omitempty"`
	GKE           *EventarcGKE           `json:"gke,omitempty"`
	HTTPEndpoint  *EventarcHTTPEndpoint  `json:"httpEndpoint,omitempty"`
	NetworkConfig *EventarcNetworkConfig `json:"networkConfig,omitempty"`
}

// EventarcCloudRun is a Cloud Run service.
type EventarcCloudRun struct {
	Service string `json:"service,omitempty"`
	Region  string `json:"region,omitempty"`
	Path    string `json:"path,omitempty"`
}

// EventarcGKE is a service of a GKE cluster.
type EventarcGKE struct {
	Cluster   string `json:"cluster,omitempty"`
	Location  string `json:"location,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Service   string `json:"service,omitempty"`
	Path      string `json:"path,omitempty"`
}

// EventarcHTTPEndpoint is an HTTP endpoint of a VPC network.
type EventarcHTTPEndpoint struct {
	URI string `json:"uri,omitempty"`
}

// EventarcNetworkConfig is the network of an HTTPEndpoint.
type EventarcNetworkConfig struct {
	NetworkAttachment string `json:"networkAttachment,omitempty"`
}

// EventarcDestinationSummary identifies a destination in the ARN of the target
// of its rule, or is "" when dest names nothing.
func EventarcDestinationSummary(dest *EventarcDestination) string {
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

// EventarcMaskTouches reports whether an update mask can change the named field.
func EventarcMaskTouches(mask []string, field string) bool {
	if len(mask) == 0 || slices.Contains(mask, "*") {
		return true
	}

	return slices.ContainsFunc(mask, func(p string) bool {
		top, _, _ := strings.Cut(p, ".")
		return top == field
	})
}
