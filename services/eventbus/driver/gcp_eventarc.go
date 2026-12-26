package driver

import "context"

// Eventarc resource kinds served by EventarcResources. Each value is the
// collection segment of the resource name, except GoogleChannelConfig, which is
// the one singleton of a location.
const (
	EventarcChannel             = "channels"
	EventarcChannelConnection   = "channelConnections"
	EventarcGoogleChannelConfig = "googleChannelConfig"
	EventarcMessageBus          = "messageBuses"
	EventarcEnrollment          = "enrollments"
	EventarcPipeline            = "pipelines"
	EventarcGoogleAPISource     = "googleApiSources"
)

// EventarcRef addresses one GCP Eventarc resource. ID is empty for
// GoogleChannelConfig and when listing.
type EventarcRef struct {
	Project  string
	Location string
	Kind     string
	ID       string
}

// Name returns the full resource name of the reference.
func (r EventarcRef) Name() string {
	name := "projects/" + r.Project + "/locations/" + r.Location + "/" + r.Kind
	if r.ID == "" {
		return name
	}

	return name + "/" + r.ID
}

// EventarcResource is a GCP Eventarc resource other than a trigger.
type EventarcResource struct {
	Ref EventarcRef
	// Spec holds the caller-settable fields under their Eventarc v1 JSON names.
	Spec map[string]any

	UID        string
	Etag       string
	CreateTime string
	UpdateTime string

	// State, ActivationToken and PubsubTopic are set on channels only.
	State           string
	ActivationToken string
	PubsubTopic     string
}

// EventarcEventType is one event type a provider offers to triggers.
type EventarcEventType struct {
	Type        string
	Description string
	Attributes  []EventarcAttribute
}

// EventarcAttribute is one attribute an event type can be filtered on.
type EventarcAttribute struct {
	Attribute            string
	Required             bool
	PathPatternSupported bool
}

// EventarcProvider is a source of events a trigger can filter on.
type EventarcProvider struct {
	ID          string
	DisplayName string
	EventTypes  []EventarcEventType
}

// EventarcResources serves GCP Eventarc's channels and Advanced resources.
// AWS and Azure event buses do not implement it.
type EventarcResources interface {
	// EventarcProviders lists the event providers, ordered by id.
	EventarcProviders(ctx context.Context) []EventarcProvider
	// CreateEventarcResource validates and stores a resource.
	// With validateOnly it returns what would be stored and changes nothing.
	CreateEventarcResource(
		ctx context.Context, ref EventarcRef, spec map[string]any, validateOnly bool,
	) (*EventarcResource, error)
	// GetEventarcResource returns one resource.
	GetEventarcResource(ctx context.Context, ref EventarcRef) (*EventarcResource, error)
	// ListEventarcResources lists one kind in a project and location.
	// Results are ordered by name, and a location of "-" lists every location.
	ListEventarcResources(ctx context.Context, ref EventarcRef) ([]EventarcResource, error)
	// UpdateEventarcResource applies a field-masked update.
	// An empty mask replaces every field present in spec.
	UpdateEventarcResource(
		ctx context.Context, ref EventarcRef, spec map[string]any, mask []string, validateOnly bool,
	) (*EventarcResource, error)
	// DeleteEventarcResource removes a resource and returns it.
	// A non-empty etag must match the stored one.
	DeleteEventarcResource(
		ctx context.Context, ref EventarcRef, etag string, validateOnly bool,
	) (*EventarcResource, error)
}

// EventarcTriggerConfig is a new GCP Eventarc trigger, stored as a rule of its
// backing bus.
type EventarcTriggerConfig struct {
	Rule    RuleConfig
	Targets []Target

	// Transport creates the topic and subscription the trigger's events travel
	// on. Nil creates none.
	Transport func(ctx context.Context) error
}

// EventarcTriggers creates GCP Eventarc triggers.
// AWS and Azure event buses do not implement it.
type EventarcTriggers interface {
	// CreateEventarcTrigger stores a trigger whose name is free on its bus.
	// Of concurrent creates of one name exactly one succeeds; the others get
	// AlreadyExists. Transport runs through lifecycle.Defer, after the name is
	// taken and no lock is held. When it fails the trigger is removed again; a
	// caller that needs the error keeps it in its Transport function and sets
	// the lifecycle.Boundary itself.
	CreateEventarcTrigger(ctx context.Context, cfg *EventarcTriggerConfig) (*Rule, error)
}
