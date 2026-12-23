package cloudfunctions

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// ValidateRuntime rejects a deploy that names no runtime. Real Cloud Functions
// requires one when a function is first deployed (BuildConfig.runtime in v2,
// runtime in v1).
func ValidateRuntime(field, runtime string) error {
	if runtime == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: a runtime is required to deploy a function.", field)
	}

	return nil
}

// Gen1Trigger describes the trigger of a 1st gen function. Event holds the
// eventTrigger of an event-driven function and is nil for an HTTP one.
type Gen1Trigger struct {
	HTTPS bool
	Event *EventTrigger
}

// EventTrigger is the part of an eventTrigger the rules check.
type EventTrigger struct {
	EventType string
	Resource  string
}

// ValidateGen1Trigger applies the v1 trigger oneof: a function has exactly one
// of httpsTrigger and eventTrigger, and an eventTrigger names its eventType and
// resource.
func ValidateGen1Trigger(t Gen1Trigger) error {
	switch {
	case !t.HTTPS && t.Event == nil:
		return cerrors.New(cerrors.InvalidArgument,
			"function.trigger: one of httpsTrigger or eventTrigger is required.")
	case t.HTTPS && t.Event != nil:
		return cerrors.New(cerrors.InvalidArgument,
			"function.trigger: only one of httpsTrigger or eventTrigger may be set.")
	case t.Event == nil:
		return nil
	case t.Event.EventType == "":
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.event_type: field is required.")
	case t.Event.Resource == "":
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.resource: field is required.")
	}

	return nil
}

// ValidateGen2EventTrigger requires the eventType of a 2nd gen eventTrigger.
func ValidateGen2EventTrigger(eventType string) error {
	if eventType == "" {
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.event_type: field is required.")
	}

	return nil
}
