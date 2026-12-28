package driver

import "context"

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
