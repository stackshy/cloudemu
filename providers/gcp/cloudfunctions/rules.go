package cloudfunctions

import (
	"cmp"
	"context"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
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
	eventFilterMethod    = "methodName"
	gen1TopicFormat      = "projects/{project}/topics/{topic}"
	gen1BucketFormat     = "projects/_/buckets/{bucket}"
	gen1FirestoreFormat  = "projects/{project}/databases/{database}/documents/{path}"
	gen1FirebaseDBFormat = "projects/{project}/instances/{instance}/refs/{path}"
	gen1AnalyticsFormat  = "projects/{project}/events/{event}"
	gen1ProjectFormat    = "projects/{project}"
	gen1AnyProjectFormat = "projects/..."
)

// The fields of the v1 source oneof.
const (
	fieldSourceArchive    = "sourceArchiveUrl"
	fieldSourceUpload     = "sourceUploadUrl"
	fieldSourceRepository = "sourceRepository"
)

// The proto paths of the runtime environment variables of a v1 and a v2 deploy.
const (
	gen1EnvironmentField = "function.environment_variables"
	gen2EnvironmentField = "function.service_config.environment_variables"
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
//
//cloudemu:nointercept reads the region table; no Cloud Functions operation
func (m *Mock) Locations() []string {
	regions := publishedRegions()

	if own := m.DefaultLocation(); !slices.Contains(regions, own) {
		regions = append(regions, own)
	}

	return regions
}

// LocationGenerations implements driver.GCPFunctions.
//
//cloudemu:nointercept reads the region table; no Cloud Functions operation
func (m *Mock) LocationGenerations(location string) []driver.FunctionGeneration {
	var out []driver.FunctionGeneration

	if m.checkLocation(location, EnvironmentGen1) == nil {
		out = append(out, driver.FunctionGen1)
	}

	if m.checkLocation(location, EnvironmentGen2) == nil {
		out = append(out, driver.FunctionGen2)
	}

	return out
}

// DefaultLocation is the region of a function created without one, such as
// through the Go library.
//
//cloudemu:nointercept reads the region table; no Cloud Functions operation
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

// ValidateGen1Trigger applies the v1 trigger oneof: a function has exactly one
// of httpsTrigger and eventTrigger, and an eventTrigger names a valid eventType
// and a resource matching the pattern expected for that eventType.
func ValidateGen1Trigger(t driver.Gen1Trigger) error {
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

// projectsSegment starts a resource name.
const projectsSegment = "projects"

// The Cloud Storage event types of a 1st gen trigger.
const (
	eventObjectFinalize       = "google.storage.object.finalize"
	eventObjectDelete         = "google.storage.object.delete"
	eventObjectArchive        = "google.storage.object.archive"
	eventObjectMetadataUpdate = "google.storage.object.metadataUpdate"
)

func gen1ResourcePattern(eventType string) (pattern *regexp.Regexp, format string, ok bool) {
	switch eventType {
	case "google.pubsub.topic.publish", "providers/cloud.pubsub/eventTypes/topic.publish":
		return pubsubTopicPattern, gen1TopicFormat, true
	case eventObjectFinalize,
		eventObjectDelete,
		eventObjectArchive,
		eventObjectMetadataUpdate,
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
// serviceName and a methodName filter.
func ValidateGen2EventTrigger(et *driver.Gen2EventTrigger) error {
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

	return validateGen2EventFilters(et)
}

func validateGen2EventFilters(et *driver.Gen2EventTrigger) error {
	if strings.HasPrefix(et.EventType, gen2StoragePrefix) && !hasEventFilter(et.EventFilters, eventFilterBucket) {
		return cerrors.New(cerrors.InvalidArgument,
			"function.event_trigger.event_filters: a Cloud Storage trigger requires a non-empty 'bucket' filter.")
	}

	if et.EventType != gen2AuditLogEvent {
		return nil
	}

	for _, attribute := range []string{eventFilterService, eventFilterMethod} {
		if !hasEventFilter(et.EventFilters, attribute) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"function.event_trigger.event_filters: an audit-log trigger requires a non-empty '%s' filter.", attribute)
		}
	}

	return nil
}

func hasEventFilter(filters []driver.Gen2EventFilter, attr string) bool {
	for _, f := range filters {
		if f.Attribute == attr && f.Value != "" {
			return true
		}
	}

	return false
}

// FunctionOrderDescending implements driver.GCPFunctions.
//
//cloudemu:nointercept checks a list parameter; the client operation is ListGen2Functions
func (*Mock) FunctionOrderDescending(field, direction string, scalar bool) (bool, error) {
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

// CheckFunctionRevision implements driver.GCPFunctions. Only the current
// version of a 1st gen function is kept.
//
//cloudemu:nointercept checks a get parameter; the client operation is GetFunction
func (*Mock) CheckFunctionRevision(name, requested, current string) error {
	if requested == "" || requested == current {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "revision %s of function %s not found", requested, functionID(name))
}

// gen1Limits are the v1 deployment limits. A zero value is unset.
type gen1Limits struct {
	memoryMB, timeoutSeconds, minInstances, maxInstances int
}

// Limits of a 1st gen function, from https://cloud.google.com/functions/quotas.
const maxGen1TimeoutSeconds = 540

// gen1MemoryTiers are the memory sizes, in MB, a 1st gen function can have.
func gen1MemoryTiers() []int {
	return []int{128, 256, 512, 1024, 2048, 4096, 8192}
}

// checkGen1Limits rejects v1 deployment limits outside the published ranges. A
// zero value is unset: it takes the default, or for the instances no limit.
func checkGen1Limits(limits gen1Limits) error {
	switch tiers := gen1MemoryTiers(); {
	case limits.memoryMB != 0 && !slices.Contains(tiers, limits.memoryMB):
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.available_memory_mb: invalid value %d, must be one of %v.", limits.memoryMB, tiers)
	case limits.timeoutSeconds < 0 || limits.timeoutSeconds > maxGen1TimeoutSeconds:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.timeout: invalid value %ds, must be positive and at most %ds.", limits.timeoutSeconds, maxGen1TimeoutSeconds)
	case limits.minInstances < 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.min_instances: invalid value %d, must not be negative.", limits.minInstances)
	case limits.maxInstances < 0:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.max_instances: invalid value %d, must not be negative.", limits.maxInstances)
	case limits.maxInstances != 0 && limits.minInstances > limits.maxInstances:
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.min_instances: %d must not be greater than max_instances %d.", limits.minInstances, limits.maxInstances)
	}

	return nil
}

// checkLabels rejects label keys and values outside the label rules.
func checkLabels(labels map[string]string) error {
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

// checkEnvironment rejects the keys a runtime environment variable
// cannot have: https://docs.cloud.google.com/functions/docs/configuring/env-var.
func checkEnvironment(field string, variables map[string]string) error {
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

// checkSource applies the source oneof of a deploy: exactly one of its
// members is set. message is the proto path of the message with the oneof, and
// set lists the members the request sets.
func checkSource(message, oneof string, members, set []string) error {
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

// checkPublishedLocation rejects a deploy to a location Cloud Functions does not
// offer to the environment, GEN_1 or GEN_2.
func checkPublishedLocation(location, environment string) error {
	if environment == EnvironmentGen1 && slices.Contains(gen2OnlyRegions(), location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"location: %q does not support %s functions; use %s or another location.", location, EnvironmentGen1, EnvironmentGen2)
	}

	if !slices.Contains(publishedRegions(), location) {
		return cerrors.Newf(cerrors.InvalidArgument, "location: %q is not a Cloud Functions location.", location)
	}

	return nil
}

// checkLocation also accepts the backend's own region when it is one Google
// does not list.
func (m *Mock) checkLocation(location, environment string) error {
	if location == m.DefaultLocation() && !slices.Contains(publishedRegions(), location) {
		return nil
	}

	return checkPublishedLocation(location, environment)
}

// newFunctionID returns the id a create gives a function under parent, from the
// resource name in its body or, without one, the functionId parameter. A name
// under another project or location does not belong to parent.
func newFunctionID(parent, name, functionID string) (string, error) {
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

// NewFunctionID implements driver.GCPFunctions.
//
//cloudemu:nointercept reads the name of a create; no Cloud Functions operation
func (m *Mock) NewFunctionID(parent, name, requested string, generation driver.FunctionGeneration) (string, error) {
	environment := EnvironmentGen1
	if generation == driver.FunctionGen2 {
		environment = EnvironmentGen2
	}

	if err := m.checkLocation(path.Base(parent), environment); err != nil {
		return "", err
	}

	return newFunctionID(parent, name, requested)
}

// checkDeployMaps applies the rules of the labels and the runtime environment
// variables of a deploy. field is the proto path of the variables.
func checkDeployMaps(labels map[string]string, field string, variables map[string]string) error {
	if err := checkLabels(labels); err != nil {
		return err
	}

	return checkEnvironment(field, variables)
}

// checkGen1Config applies the rules of a 1st gen function to the portable
// settings a deploy sets. An unset one is not checked.
func checkGen1Config(cfg *driver.FunctionConfig) error {
	if err := checkDeployMaps(cfg.Tags, gen1EnvironmentField, cfg.Environment); err != nil {
		return err
	}

	return checkGen1Limits(gen1Limits{memoryMB: cfg.Memory, timeoutSeconds: cfg.Timeout})
}

// checkGen1Deploy applies the rules of what a 1st gen deploy leaves a function
// with besides its portable settings.
func checkGen1Deploy(meta *driver.Gen1Metadata) error {
	if et := meta.EventTrigger; et != nil {
		if err := ValidateGen1Trigger(driver.Gen1Trigger{Event: et}); err != nil {
			return err
		}
	}

	if err := checkGen1Timeout(meta.Timeout); err != nil {
		return err
	}

	return checkGen1Limits(gen1Limits{minInstances: meta.MinInstances, maxInstances: meta.MaxInstances})
}

// gen1TimeoutPattern is a protobuf JSON Duration that is not negative.
var gen1TimeoutPattern = regexp.MustCompile(`^\d+(\.\d{1,9})?s$`)

// checkGen1Timeout rejects a timeout of the metadata that is no Duration in the
// published range. An empty one is unset.
func checkGen1Timeout(timeout string) error {
	if timeout == "" {
		return nil
	}

	if gen1TimeoutPattern.MatchString(timeout) {
		seconds, err := strconv.ParseFloat(strings.TrimSuffix(timeout, "s"), 64)
		if err == nil && seconds <= maxGen1TimeoutSeconds {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"function.timeout: invalid value %q, must be a duration of at most %ds.", timeout, maxGen1TimeoutSeconds)
}

// gen1Sources lists the members of the v1 source oneof meta sets.
func gen1Sources(meta *driver.Gen1Metadata) []string {
	var set []string

	if meta.SourceArchiveURL != "" {
		set = append(set, fieldSourceArchive)
	}

	if meta.SourceRepository != nil && meta.SourceRepository.URL != "" {
		set = append(set, fieldSourceRepository)
	}

	if meta.SourceUploadURL != "" {
		set = append(set, fieldSourceUpload)
	}

	return set
}

func checkGen1Source(meta *driver.Gen1Metadata) error {
	return checkSource("function", "source_code",
		[]string{fieldSourceArchive, fieldSourceRepository, fieldSourceUpload}, gen1Sources(meta))
}

// ValidateGen1Function implements driver.GCPFunctions.
//
//cloudemu:nointercept a check before the intercepted create; no Cloud Functions operation
func (*Mock) ValidateGen1Function(runtime string, trigger driver.Gen1Trigger) error {
	if err := ValidateRuntime("function.runtime", runtime); err != nil {
		return err
	}

	return ValidateGen1Trigger(trigger)
}

// ValidateGen1Deployment implements driver.GCPFunctions.
//
//cloudemu:nointercept a check before the intercepted create; no Cloud Functions operation
//nolint:gocritic // hugeParam: interface method signature.
func (m *Mock) ValidateGen1Deployment(cfg driver.FunctionConfig, meta driver.Gen1Metadata, trigger driver.Gen1Trigger) error {
	if err := m.validateRuntime("function.runtime", cfg.Runtime, EnvironmentGen1); err != nil {
		return err
	}

	if err := ValidateGen1Trigger(trigger); err != nil {
		return err
	}

	if err := checkGen1Config(&cfg); err != nil {
		return err
	}

	if err := checkGen1Deploy(&meta); err != nil {
		return err
	}

	return checkGen1Source(&meta)
}

// The memory in MB and the timeout in seconds of a 1st gen function that is
// created without them.
const (
	gen1DefaultMemory  = 256
	gen1DefaultTimeout = 60
)

// NewGen1Deployment implements driver.GCPFunctions.
//
//cloudemu:nointercept the second step of the intercepted NewGen1Function
func (*Mock) NewGen1Deployment(_ context.Context, cfg *driver.FunctionConfig) error {
	cfg.Handler = cmp.Or(cfg.Handler, functionID(cfg.Name))
	cfg.Memory = cmp.Or(cfg.Memory, gen1DefaultMemory)
	cfg.Timeout = cmp.Or(cfg.Timeout, gen1DefaultTimeout)

	return nil
}

// NewGen1Function implements driver.GCPFunctions.
func (*Mock) NewGen1Function(_ context.Context, cfg *driver.FunctionConfig, fromSource bool) error {
	if fromSource && cfg.Handler == "" {
		return cerrors.New(cerrors.InvalidArgument, "entryPoint is required")
	}

	if cfg.Memory == 0 {
		cfg.Memory = gen1DefaultMemory
	}

	if cfg.Timeout == 0 {
		cfg.Timeout = gen1DefaultTimeout
	}

	return nil
}

// CheckGen1Name implements driver.GCPFunctions.
func (m *Mock) CheckGen1Name(ctx context.Context, name string) error {
	_, err := m.GetGen2Function(ctx, name)

	switch {
	case cerrors.IsNotFound(err):
		return nil
	case err != nil:
		return err
	}

	return cerrors.Newf(cerrors.NotFound, "function %s not found", name[strings.LastIndex(name, "/")+1:])
}

// CheckSourceDigest implements driver.GCPFunctions. A direct Go update changes
// the source without a new version.
//
//cloudemu:nointercept checks a download URL; the client operation is FunctionSource
func (*Mock) CheckSourceDigest(name, want, current string) error {
	if want != "" && want != current {
		return cerrors.Newf(cerrors.NotFound, "the source of function %s has changed since this URL was made", name)
	}

	return nil
}
