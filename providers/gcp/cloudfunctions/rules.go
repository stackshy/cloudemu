package cloudfunctions

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// functionNamePattern is the name rule gcloud enforces: 1 to 63 characters,
// starting with a letter and not ending with a hyphen or underscore.
var functionNamePattern = regexp.MustCompile(`^[A-Za-z]([-_A-Za-z0-9]{0,61}[A-Za-z0-9])?$`)

// Label keys and values, from https://docs.cloud.google.com/resource-manager/docs/labels-overview.
// International letters are allowed, and a value may be empty.
var (
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

var gcpRegionPattern = regexp.MustCompile(`^[a-z]+-[a-z]+\d$`)

var (
	pubsubTopicPattern         = regexp.MustCompile(`^projects/[^/]+/topics/[^/]+$`)
	storageBucketPattern       = regexp.MustCompile(`^projects/[^/]+/buckets/[^/]+$`)
	firestoreDocumentPattern   = regexp.MustCompile(`^projects/[^/]+/databases/[^/]+/documents/.+$`)
	firebaseDatabasePattern    = regexp.MustCompile(`^projects/[^/]+/instances/[^/]+/refs/.*$`)
	firebaseAnalyticsPattern   = regexp.MustCompile(`^projects/[^/]+/events/[^/]+$`)
	projectResourcePattern     = regexp.MustCompile(`^projects/[^/]+$`)
	gen1AnyProjectResource     = regexp.MustCompile(`^projects/[^/]+(/.+)?$`)
	gen1LegacyEventTypePattern = regexp.MustCompile(`^providers/[^/]+/eventTypes/[^./]+(\.[^./]+)+$`)
	gen1GoogleEventTypePattern = regexp.MustCompile(`^google\.[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)+$`)
	gen2EventTypePattern       = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-zA-Z0-9_-]+)+$`)
)

const (
	gen2PubsubEventType  = "google.cloud.pubsub.topic.v1.messagePublished"
	gen2StoragePrefix    = "google.cloud.storage.object.v1."
	gen2AuditLogEvent    = "google.cloud.audit.log.v1.written"
	eventFilterBucket    = "bucket"
	eventFilterService   = "serviceName"
	gen1TopicFormat      = "projects/{project}/topics/{topic}"
	gen1BucketFormat     = "projects/_/buckets/{bucket}"
	gen1FirestoreFormat  = "projects/{project}/databases/{database}/documents/{path}"
	gen1FirebaseDBFormat = "projects/{project}/instances/{instance}/refs/{path}"
	gen1AnalyticsFormat  = "projects/{project}/events/{event}"
	gen1ProjectFormat    = "projects/{project}"
	gen1AnyProjectFormat = "projects/..."
)

// ValidateFunctionName rejects a function id outside the naming rule.
func ValidateFunctionName(name string) error {
	if !functionNamePattern.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.name: %q must contain only letters, digits, underscores and hyphens, start with a letter, "+
				"not end with a hyphen or underscore, and be at most 63 characters long.", name)
	}

	return nil
}

const defaultRegion = "us-central1"

// Locations are the regions Cloud Functions is offered in, always including the
// mock's own.
func (m *Mock) Locations() []string {
	regions := publishedRegions()

	if own := m.DefaultLocation(); !slices.Contains(regions, own) {
		regions = append(regions, own)
	}

	return regions
}

// DefaultLocation is the region of a function created without one, such as
// through the Go library.
func (m *Mock) DefaultLocation() string {
	if m.opts.Region == "" || !gcpRegionPattern.MatchString(m.opts.Region) {
		return defaultRegion
	}

	return m.opts.Region
}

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

// EventFilter is one eventTrigger.eventFilters entry of a 2nd gen function.
type EventFilter struct {
	Attribute string
	Operator  string
	Value     string
}

// Gen2EventTrigger is the part of a 2nd gen eventTrigger the rules check.
type Gen2EventTrigger struct {
	EventType    string
	PubsubTopic  string
	EventFilters []EventFilter
}

// ValidateGen1Trigger applies the v1 trigger oneof: a function has exactly one
// of httpsTrigger and eventTrigger, and an eventTrigger names a valid eventType
// and a resource matching the pattern expected for that eventType.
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

	return validateGen1EventPattern(t.Event.EventType, t.Event.Resource)
}

func validateGen1EventPattern(eventType, resource string) error {
	pattern, format, ok := gen1ResourcePattern(eventType)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.event_trigger.event_type: unsupported eventType %q.", eventType)
	}

	if !pattern.MatchString(resource) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.event_trigger.resource: The resource type must match the pattern expected for an eventType %q (got %q, want %s).",
			eventType, resource, format)
	}

	return nil
}

func gen1ResourcePattern(eventType string) (pattern *regexp.Regexp, format string, ok bool) {
	switch eventType {
	case "google.pubsub.topic.publish", "providers/cloud.pubsub/eventTypes/topic.publish":
		return pubsubTopicPattern, gen1TopicFormat, true
	case "google.storage.object.finalize",
		"google.storage.object.delete",
		"google.storage.object.archive",
		"google.storage.object.metadataUpdate",
		"providers/cloud.storage/eventTypes/object.change":
		return storageBucketPattern, gen1BucketFormat, true
	case "providers/cloud.firestore/eventTypes/document.write",
		"providers/cloud.firestore/eventTypes/document.create",
		"providers/cloud.firestore/eventTypes/document.update",
		"providers/cloud.firestore/eventTypes/document.delete":
		return firestoreDocumentPattern, gen1FirestoreFormat, true
	case "providers/google.firebase.database/eventTypes/ref.write",
		"providers/google.firebase.database/eventTypes/ref.create",
		"providers/google.firebase.database/eventTypes/ref.update",
		"providers/google.firebase.database/eventTypes/ref.delete":
		return firebaseDatabasePattern, gen1FirebaseDBFormat, true
	case "providers/google.firebase.analytics/eventTypes/event.log":
		return firebaseAnalyticsPattern, gen1AnalyticsFormat, true
	case "providers/firebase.auth/eventTypes/user.create",
		"providers/firebase.auth/eventTypes/user.delete",
		"google.firebase.remoteconfig.update":
		return projectResourcePattern, gen1ProjectFormat, true
	default:
		if gen1LegacyEventTypePattern.MatchString(eventType) || gen1GoogleEventTypePattern.MatchString(eventType) {
			return gen1AnyProjectResource, gen1AnyProjectFormat, true
		}

		return nil, "", false
	}
}

// ValidateGen2EventTrigger validates a 2nd gen eventTrigger: eventType is
// required and well-formed, pubsubTopic is only allowed for Pub/Sub
// messagePublished events and must match projects/{project}/topics/{topic},
// Cloud Storage triggers need a bucket filter, and audit log triggers need a
// serviceName filter.
func ValidateGen2EventTrigger(et Gen2EventTrigger) error {
	if et.EventType == "" {
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.event_type: field is required.")
	}

	if et.PubsubTopic != "" {
		if et.EventType != gen2PubsubEventType {
			return cerrors.Newf(cerrors.InvalidArgument,
				"function.event_trigger.pubsub_topic: is only valid for events of type %s.", gen2PubsubEventType)
		}

		if !pubsubTopicPattern.MatchString(et.PubsubTopic) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"function.event_trigger.pubsub_topic: %q must match %s.", et.PubsubTopic, gen1TopicFormat)
		}
	}

	if !gen2EventTypePattern.MatchString(et.EventType) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.event_trigger.event_type: invalid eventType %q.", et.EventType)
	}

	if strings.HasPrefix(et.EventType, gen2StoragePrefix) && !hasEventFilter(et.EventFilters, eventFilterBucket) {
		return cerrors.New(cerrors.InvalidArgument,
			"function.event_trigger.event_filters: a Cloud Storage trigger requires a non-empty 'bucket' filter.")
	}

	if et.EventType == gen2AuditLogEvent && !hasEventFilter(et.EventFilters, eventFilterService) {
		return cerrors.New(cerrors.InvalidArgument,
			"function.event_trigger.event_filters: an audit-log trigger requires a non-empty 'serviceName' filter.")
	}

	return nil
}

func hasEventFilter(filters []EventFilter, attr string) bool {
	for _, f := range filters {
		if f.Attribute == attr && f.Value != "" {
			return true
		}
	}

	return false
}

// Rules holds the stateless Cloud Functions rules shared with wrapped drivers.
type Rules struct{}

// FunctionOrderDescending validates the field and direction of a v2 orderBy term.
func (Rules) FunctionOrderDescending(field, direction string, scalar bool) (bool, error) {
	const descending = "desc"

	if direction != "" && direction != "asc" && direction != descending {
		return false, cerrors.Newf(cerrors.InvalidArgument,
			"order_by: invalid direction %q of field %q, must be \"asc\" or \"desc\".", direction, field)
	}

	if !scalar {
		return false, cerrors.Newf(cerrors.InvalidArgument, "order_by: cannot sort functions by field %q.", field)
	}

	return direction == descending, nil
}

// CheckFunctionExists rejects a request for a function that does not exist.
func (Rules) CheckFunctionExists(functionID string, exists bool) error {
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", functionID)
	}

	return nil
}

// CheckFunctionRevision rejects a v2 get of a version a 1st gen function does
// not have. Only the current version is kept. The revision is only valid for a
// 1st gen function, so it does not affect a 2nd gen one.
func (Rules) CheckFunctionRevision(functionID, environment, requested, current string) error {
	if requested == "" || environment != EnvironmentGen1 || requested == current {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "revision %s of function %s not found", requested, functionID)
}

// CheckRunServiceName rejects a 2nd gen deploy whose Cloud Run service name
// belongs to a service the function does not own.
func (Rules) CheckRunServiceName(service string, taken bool) error {
	if taken {
		return cerrors.Newf(cerrors.AlreadyExists,
			"Could not create Cloud Run service %s. A Cloud Run service with this name already exists. "+
				"Please redeploy the function with a different name.", service)
	}

	return nil
}

// FunctionEntryPoint defaults the entry point of a function to its ID.
func (Rules) FunctionEntryPoint(functionID, entryPoint string) string {
	return cmp.Or(entryPoint, functionID)
}

// ApplyGen1Defaults fills unset deployment settings.
func (r Rules) ApplyGen1Defaults(project, functionID string, settings *driver.Gen1Settings) {
	const (
		defaultMemoryMB       = 256
		defaultTimeoutSeconds = 60
	)

	settings.EntryPoint = r.FunctionEntryPoint(functionID, settings.EntryPoint)
	settings.MemoryMB = cmp.Or(settings.MemoryMB, defaultMemoryMB)
	settings.TimeoutSeconds = cmp.Or(settings.TimeoutSeconds, defaultTimeoutSeconds)
	settings.ServiceAccountEmail = cmp.Or(settings.ServiceAccountEmail, project+"@appspot.gserviceaccount.com")
	settings.IngressSettings = cmp.Or(settings.IngressSettings, "ALLOW_ALL")
	settings.DockerRegistry = cmp.Or(settings.DockerRegistry, "ARTIFACT_REGISTRY")
}

// Limits of a 1st gen function, from https://cloud.google.com/functions/quotas.
const maxGen1TimeoutSeconds = 540

// gen1MemoryTiers are the memory sizes, in MB, a 1st gen function can have.
func gen1MemoryTiers() []int {
	return []int{128, 256, 512, 1024, 2048, 4096, 8192}
}

// CheckGen1Limits rejects v1 deployment limits outside the published ranges. A
// zero value is unset: it takes the default, or for the instances no limit.
func (Rules) CheckGen1Limits(limits driver.Gen1Limits) error {
	switch tiers := gen1MemoryTiers(); {
	case limits.MemoryMB != 0 && !slices.Contains(tiers, limits.MemoryMB):
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.available_memory_mb: invalid value %d, must be one of %v.", limits.MemoryMB, tiers)
	case limits.TimeoutSeconds < 0 || limits.TimeoutSeconds > maxGen1TimeoutSeconds:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.timeout: invalid value %ds, must be positive and at most %ds.", limits.TimeoutSeconds, maxGen1TimeoutSeconds)
	case limits.MinInstances < 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.min_instances: invalid value %d, must not be negative.", limits.MinInstances)
	case limits.MaxInstances < 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.max_instances: invalid value %d, must not be negative.", limits.MaxInstances)
	case limits.MaxInstances != 0 && limits.MinInstances > limits.MaxInstances:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.min_instances: %d must not be greater than max_instances %d.", limits.MinInstances, limits.MaxInstances)
	}

	return nil
}

// CheckFunctionLabels rejects label keys and values outside the label rules.
func (Rules) CheckFunctionLabels(labels map[string]string) error {
	const rule = "keys and values can contain only lowercase letters, numeric characters, underscores, and dashes, " +
		"with at most 63 characters, and a key must start with a letter."

	for _, key := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyPattern.MatchString(key) {
			return cerrors.Newf(cerrors.InvalidArgument, "function.labels: invalid label key %q: %s", key, rule)
		}

		if !labelValuePattern.MatchString(labels[key]) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"function.labels: invalid value %q of label %q: %s", labels[key], key, rule)
		}
	}

	return nil
}

// CheckFunctionEnvironment rejects the keys a runtime environment variable
// cannot have: https://docs.cloud.google.com/functions/docs/configuring/env-var.
func (Rules) CheckFunctionEnvironment(field string, variables map[string]string) error {
	const reservedPrefix = "X_GOOGLE_"

	for _, key := range slices.Sorted(maps.Keys(variables)) {
		var reason string

		switch {
		case key == "":
			reason = "keys can't be an empty string."
		case strings.Contains(key, "="):
			reason = "keys can't contain the '=' character."
		case strings.HasPrefix(key, reservedPrefix):
			reason = "keys can't contain the prefix " + reservedPrefix + "."
		default:
			continue
		}

		return cerrors.Newf(cerrors.InvalidArgument, "%s: invalid key %q, %s", field, key, reason)
	}

	return nil
}

// CheckFunctionSource applies the source oneof of a deploy: exactly one of its
// members is set. message is the proto path of the message with the oneof, and
// set lists the members the request sets.
func (Rules) CheckFunctionSource(message, oneof string, members, set []string) error {
	switch len(set) {
	case 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: a source is required to deploy a function, set one of %s.", message, strings.Join(members, ", "))
	case 1:
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value at '%s' (oneof), oneof field '%s' is already set. Cannot set '%s'", message, oneof, set[1])
	}
}

// gen1Regions are the regions of 1st gen functions, from
// https://docs.cloud.google.com/functions/1stgendocs/locations.
func gen1Regions() []string {
	return []string{
		"asia-east1", "asia-east2", "asia-northeast1", "asia-northeast2", "asia-northeast3", "asia-south1",
		"asia-southeast1", "asia-southeast2", "australia-southeast1", "europe-central2", "europe-west1",
		"europe-west2", "europe-west3", "europe-west6", "northamerica-northeast1", "southamerica-east1",
		defaultRegion, "us-east1", "us-east4", "us-west1", "us-west2", "us-west3", "us-west4",
	}
}

// gen2OnlyRegions are the other regions of 2nd gen functions, which run
// everywhere Cloud Run does: https://docs.cloud.google.com/functions/docs/locations.
func gen2OnlyRegions() []string {
	return []string{
		"africa-south1", "asia-south2", "asia-southeast3", "australia-southeast2", "europe-north1", "europe-north2",
		"europe-southwest1", "europe-west10", "europe-west12", "europe-west4", "europe-west8", "europe-west9",
		"me-central1", "me-central2", "me-west1", "northamerica-northeast2", "northamerica-south1",
		"southamerica-west1", "us-east5", "us-south1",
	}
}

func publishedRegions() []string {
	regions := append(gen1Regions(), gen2OnlyRegions()...)
	slices.Sort(regions)

	return regions
}

// CheckFunctionLocation rejects a deploy to a location Cloud Functions does not
// offer to the environment, GEN_1 or GEN_2.
func (Rules) CheckFunctionLocation(location, environment string) error {
	if environment == EnvironmentGen1 && slices.Contains(gen2OnlyRegions(), location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"location: %q does not support %s functions; use %s or another location.", location, EnvironmentGen1, EnvironmentGen2)
	}

	if !slices.Contains(publishedRegions(), location) {
		return cerrors.Newf(cerrors.InvalidArgument, "location: %q is not a Cloud Functions location.", location)
	}

	return nil
}

// CheckFunctionLocation also accepts the backend's own region when it is one
// Google does not list.
func (m *Mock) CheckFunctionLocation(location, environment string) error {
	if location == m.DefaultLocation() && !slices.Contains(publishedRegions(), location) {
		return nil
	}

	return m.Rules.CheckFunctionLocation(location, environment)
}

// FunctionID returns the id a create gives a function under parent, from the
// resource name in its body or, without one, the functionId parameter. A name
// under another project or location does not belong to parent.
func (Rules) FunctionID(parent, name, functionID string) (string, error) {
	collection := parent + "/functions/"

	id, qualified := strings.CutPrefix(name, collection)
	if !qualified && strings.Contains(name, "/") {
		return "", cerrors.Newf(cerrors.InvalidArgument, "function.name: %q must match %s{function}.", name, collection)
	}

	id = cmp.Or(id, functionID)
	if id == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "function.name: a function name is required.")
	}

	return id, ValidateFunctionName(id)
}
