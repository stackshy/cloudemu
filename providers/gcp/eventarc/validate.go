package eventarc

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

var _ ebdriver.EventarcTriggerRules = (*Mock)(nil)

// Trigger request limits.
const (
	maxEventFilters = 32
	maxLabels       = 64
)

const (
	defaultContentType = "application/json"
	fieldRetryPolicy   = "retryPolicy"
)

// eventTypeAuditLogWritten is the one Eventarc direct-event type this mock
// special-cases: a Cloud Audit Log trigger must additionally carry
// "serviceName" and "methodName" filters pinning it to one API method. Real
// Eventarc's event-type catalog is otherwise open-ended: Pub/Sub, Storage,
// Firestore, Firebase, and (for channels) arbitrary third-party-provider
// strings with no fixed Google list. So validateEventFilters does not gate
// acceptance on the "type" value beyond requiring one be present.
const eventTypeAuditLogWritten = "google.cloud.audit.log.v1.written"

// eventFilter attribute names validateEventFilters looks for.
const (
	filterAttrType        = "type"
	filterAttrServiceName = "serviceName"
	filterAttrMethodName  = "methodName"
	filterAttrBucket      = "bucket"
)

// storageEventPrefix starts every Cloud Storage object event type.
const storageEventPrefix = "google.cloud.storage.object.v1."

// NewEventarcTrigger implements driver.EventarcTriggerRules.
func (m *Mock) NewEventarcTrigger(ctx context.Context, ref ebdriver.EventarcRef, t *ebdriver.EventarcTriggerSpec) error {
	if !ebdriver.ValidEventarcID(ref.ID) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid resource id %q", ref.ID)
	}

	if err := checkTrigger(t, validateTrigger(t)); err != nil {
		return err
	}

	if err := checkDestination(t.Destination); err != nil {
		return err
	}

	if err := m.checkChannel(ctx, t.Channel); err != nil {
		return err
	}

	if _, err := m.GetRule(ctx, m.busFor(ref.Project, ref.Location), ref.ID); err == nil {
		return cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists", ref.Name())
	}

	if typ, _ := filterValue(t.EventFilters, filterAttrType); t.Topic != "" && typ != ebdriver.EventarcPubsubPublished {
		return cerrors.Newf(cerrors.InvalidArgument,
			"transport.pubsub.topic can only be set for %s triggers", ebdriver.EventarcPubsubPublished)
	}

	if t.EventDataContentType == "" {
		t.EventDataContentType = defaultContentType
	}

	return nil
}

// PatchEventarcTrigger implements driver.EventarcTriggerRules.
func (*Mock) PatchEventarcTrigger(
	_ context.Context, cur, change *ebdriver.EventarcTriggerSpec, mask []string,
) (*ebdriver.EventarcTriggerSpec, error) {
	next, err := applyTriggerMask(cur, change, mask)
	if err != nil {
		return nil, err
	}

	if err := checkTrigger(next, validatePatched(next, mask)); err != nil {
		return nil, err
	}

	if ebdriver.EventarcMaskTouches(mask, "destination") {
		return next, checkDestination(next.Destination)
	}

	return next, nil
}

// checkTrigger returns msg, else checks the sizes and that a destination is set.
func checkTrigger(t *ebdriver.EventarcTriggerSpec, msg string) error {
	switch {
	case msg != "":
		return cerrors.New(cerrors.InvalidArgument, msg)
	case len(t.EventFilters) > maxEventFilters || len(t.Labels) > maxLabels:
		return cerrors.New(cerrors.InvalidArgument, "too many eventFilters or labels")
	case t.Destination == nil || ebdriver.EventarcDestinationSummary(t.Destination) == "":
		return cerrors.New(cerrors.InvalidArgument, "destination is required")
	}

	return nil
}

// SetProjectNumberResolver lets a trigger name the project of its channel by
// number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }

func (m *Mock) checkChannel(ctx context.Context, name string) error {
	if name == "" {
		return nil
	}

	// projects/{p}/locations/{l}/channels/{id}
	parts := strings.Split(name, "/")
	if len(parts) != triggerNameParts || parts[4] != ebdriver.EventarcChannel {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid channel %q", name)
	}

	if m.projectID != nil {
		if id, ok := m.projectID(parts[1]); ok {
			parts[1] = id
		}
	}

	_, err := m.GetEventarcResource(ctx, ebdriver.EventarcRef{Project: parts[1], Location: parts[3], Kind: parts[4], ID: parts[5]})

	return err
}

func checkDestination(dest *ebdriver.EventarcDestination) error {
	if err := validateDestinationShape(dest); err != nil || dest.Workflow == "" {
		return err
	}

	parts := strings.Split(dest.Workflow, "/")
	if len(parts) != triggerNameParts || parts[0] != "projects" || parts[2] != "locations" || parts[4] != "workflows" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"destination.workflow must be projects/{project}/locations/{location}/workflows/{workflow}, got %q", dest.Workflow)
	}

	return nil
}

// validateTrigger checks the eventFilters and retryPolicy of a trigger,
// returning the first INVALID_ARGUMENT message or "".
func validateTrigger(t *ebdriver.EventarcTriggerSpec) string {
	if msg := validateEventFilters(t.EventFilters); msg != "" {
		return msg
	}

	return validateRetryPolicy(t.RetryPolicy)
}

// validatePatched is validateTrigger for the fields an update mask touches.
func validatePatched(t *ebdriver.EventarcTriggerSpec, mask []string) string {
	if ebdriver.EventarcMaskTouches(mask, "eventFilters") {
		if msg := validateEventFilters(t.EventFilters); msg != "" {
			return msg
		}
	}

	if ebdriver.EventarcMaskTouches(mask, fieldRetryPolicy) {
		return validateRetryPolicy(t.RetryPolicy)
	}

	return ""
}

// validateRetryPolicy checks a trigger's retryPolicy: maxAttempts, when set,
// can only be 1.
func validateRetryPolicy(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}

	var p struct {
		MaxAttempts *int `json:"maxAttempts"`
	}

	if json.Unmarshal(raw, &p) != nil {
		return "invalid retryPolicy"
	}

	if p.MaxAttempts != nil && *p.MaxAttempts != 1 {
		return "retryPolicy.maxAttempts: the only valid value is 1"
	}

	return ""
}

// validateEventFilters checks a trigger's eventFilters against Eventarc's own
// admission-time rules: a required "type" filter (real Eventarc always
// requires one), and, for the audit-log event type, required "serviceName"
// and "methodName" filters pinning the trigger to one API method (real
// Eventarc refuses to create an unscoped audit-log trigger). The "type"
// value itself is not checked against a catalog: Eventarc's event-type space
// is open-ended (Firebase events, future Google-added types, and arbitrary
// third-party strings on a channel trigger), so rejecting an uncataloged but
// well-formed type would false-reject valid real-world configs. Returns ""
// when the filters are valid, or the INVALID_ARGUMENT message otherwise.
func validateEventFilters(filters []ebdriver.EventarcFilter) string {
	if msg := validateOperators(filters); msg != "" {
		return msg
	}

	typeValue, hasType := filterValue(filters, filterAttrType)
	if !hasType {
		return "eventFilters must include a non-empty 'type' filter"
	}

	if strings.HasPrefix(typeValue, storageEventPrefix) {
		if _, ok := filterValue(filters, filterAttrBucket); !ok {
			return "a Cloud Storage trigger requires a non-empty 'bucket' filter"
		}
	}

	if typeValue != eventTypeAuditLogWritten {
		return ""
	}

	if _, ok := filterValue(filters, filterAttrServiceName); !ok {
		return "an audit-log trigger requires a non-empty 'serviceName' filter"
	}

	if _, ok := filterValue(filters, filterAttrMethodName); !ok {
		return "an audit-log trigger requires a non-empty 'methodName' filter"
	}

	return ""
}

func validateOperators(filters []ebdriver.EventarcFilter) string {
	for i := range filters {
		switch op := filters[i].Operator; {
		case op == "":
		case op != ebdriver.EventarcMatchPathPattern:
			return "eventFilters[" + strconv.Itoa(i) + "].operator must be empty or '" + ebdriver.EventarcMatchPathPattern + "'"
		case filters[i].Attribute == filterAttrType:
			return "the 'type' filter does not support the '" + ebdriver.EventarcMatchPathPattern + "' operator"
		}
	}

	return ""
}

// filterValue returns the value of the first filter with the given attribute
// and whether one was present with a non-empty value.
func filterValue(filters []ebdriver.EventarcFilter, attr string) (string, bool) {
	for i := range filters {
		if filters[i].Attribute == attr && filters[i].Value != "" {
			return filters[i].Value, true
		}
	}

	return "", false
}

// validateDestinationShape checks that exactly one destination kind is set and
// that it carries its required fields.
func validateDestinationShape(dest *ebdriver.EventarcDestination) error {
	if destinationKinds(dest) != 1 {
		return cerrors.New(cerrors.InvalidArgument, "destination must set exactly one destination type")
	}

	if g := dest.GKE; g != nil && (g.Cluster == "" || g.Location == "" || g.Namespace == "" || g.Service == "") {
		return cerrors.New(cerrors.InvalidArgument, "a gke destination needs cluster, location, namespace and service")
	}

	if h := dest.HTTPEndpoint; h != nil && !strings.HasPrefix(h.URI, "http://") && !strings.HasPrefix(h.URI, "https://") {
		return cerrors.New(cerrors.InvalidArgument, "destination.httpEndpoint.uri must be an http or https URI")
	}

	return nil
}

func destinationKinds(dest *ebdriver.EventarcDestination) int {
	kinds := 0

	for _, set := range []bool{
		dest.CloudRun != nil, dest.CloudFunction != "", dest.Workflow != "", dest.GKE != nil, dest.HTTPEndpoint != nil,
	} {
		if set {
			kinds++
		}
	}

	return kinds
}

// mutableTriggerFields are the top-level fields triggers.patch can change.
func mutableTriggerFields() []string {
	return []string{
		"destination", "eventDataContentType", "eventFilters", "labels", fieldRetryPolicy, "serviceAccount",
	}
}

// applyTriggerMask copies the masked paths of body onto a copy of cur. gcloud
// sends nested paths such as destination.cloudRun.path.
func applyTriggerMask(cur, body *ebdriver.EventarcTriggerSpec, mask []string) (*ebdriver.EventarcTriggerSpec, error) {
	dst, err := toMap(cur)
	if err != nil {
		return nil, err
	}

	src, err := toMap(body)
	if err != nil {
		return nil, err
	}

	if len(mask) == 0 || slices.Contains(mask, "*") {
		mask = nil

		for _, f := range mutableTriggerFields() {
			if _, ok := src[f]; ok {
				mask = append(mask, f)
			}
		}
	}

	for _, path := range mask {
		segments := strings.Split(path, ".")
		if !slices.Contains(mutableTriggerFields(), segments[0]) {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid update_mask field %q", path)
		}

		copyPath(dst, src, segments)
	}

	b, err := json.Marshal(dst)
	if err != nil {
		return nil, err
	}

	out := &ebdriver.EventarcTriggerSpec{}

	return out, json.Unmarshal(b, out)
}

// copyPath replaces the value at segments in dst with the one in src, removing
// it when src has none.
func copyPath(dst, src map[string]any, segments []string) {
	key := segments[0]

	if len(segments) == 1 {
		if v, ok := src[key]; ok {
			dst[key] = v
		} else {
			delete(dst, key)
		}

		return
	}

	from, _ := src[key].(map[string]any)

	to, ok := dst[key].(map[string]any)
	if !ok {
		if from == nil {
			return
		}

		to = map[string]any{}
		dst[key] = to
	}

	copyPath(to, from, segments[1:])
}

func toMap(v *ebdriver.EventarcTriggerSpec) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}

	return out, nil
}

// triggerServices finds the Cloud Run service a destination names. The wired
// Cloud Run mock does.
type triggerServices interface {
	GetTriggerService(ctx context.Context, project, region, service string) (*crdriver.Service, error)
}

// checkRunDestination rejects a write whose Cloud Run destination holds no
// service in the trigger's project and region. A destination the write keeps as
// it was is not checked again.
func (m *Mock) checkRunDestination(ctx context.Context, project string, targets, stored []ebdriver.Target) error {
	dest := decodeDestination(targets)
	if dest == nil || dest.CloudRun == nil || dest.CloudRun.Service == "" {
		return nil
	}

	if old := decodeDestination(stored); old != nil && old.CloudRun != nil && *old.CloudRun == *dest.CloudRun {
		return nil
	}

	services, ok := m.cloudRun.(triggerServices)
	if !ok {
		return nil
	}

	if _, err := services.GetTriggerService(ctx, project, dest.CloudRun.Region, dest.CloudRun.Service); err != nil {
		return cerrors.Newf(cerrors.NotFound, "destination cloud run service %q not found", dest.CloudRun.Service)
	}

	return nil
}
