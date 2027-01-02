package eventarc

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	crdriver "github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// deliveryTimeout is how long one HTTP endpoint delivery waits for an answer.
const deliveryTimeout = 10 * time.Second

// maxDeliveries is how many HTTP endpoint deliveries of published events run at
// once.
const maxDeliveries = 64

// The metric a delivered event counts toward, by channel.
const (
	metricEventCount = "event_count"
	metricDimChannel = "channel_name"
)

// destinationTargetID mirrors the id the server/gcp/eventarc handler folds a
// trigger's destination under on the driver rule. Keep the two in sync.
const destinationTargetID = "destination"

// cloudEventSpecVersion is the CloudEvents spec version Eventarc delivers with.
const cloudEventSpecVersion = "1.0"

// FunctionInvoker invokes a Cloud Function by its (short) name with the
// CloudEvent payload. The cloudfunctions.Mock satisfies this via Invoke, so a
// trigger whose destination is a Cloud Function fires the function on a matching
// event, mirroring the Pub/Sub -> Cloud Functions delivery wired in #803.
type FunctionInvoker interface {
	Invoke(ctx context.Context, input sdrv.InvokeInput) (*sdrv.InvokeOutput, error)
}

// CloudRunInvoker delivers a request to a Cloud Run service in process. The
// cloudrun.Mock satisfies this via Invoke, so no request leaves the emulator.
type CloudRunInvoker interface {
	Invoke(ctx context.Context, name string, req crdriver.InvokeRequest) (*crdriver.InvokeResponse, error)
	GetTriggerService(ctx context.Context, project, region, service string) (*crdriver.Service, error)
}

// cloudRunDestination is the Cloud Run subset of a trigger destination.
type cloudRunDestination struct {
	Service string `json:"service,omitempty"`
	Region  string `json:"region,omitempty"`
	Path    string `json:"path,omitempty"`
}

// triggerDestination is the parsed form of the Eventarc destination the server
// handler serializes into the driver Target's Input. It intentionally mirrors
// server/gcp/eventarc.destinationJSON: the two packages can't share a type
// (provider must not import server), so the wire-compatible subset is redefined
// here.
type triggerDestination struct {
	CloudRun      *cloudRunDestination `json:"cloudRun,omitempty"`
	CloudFunction string               `json:"cloudFunction,omitempty"`
	Workflow      string               `json:"workflow,omitempty"`
	HTTPEndpoint  *httpDestination     `json:"httpEndpoint,omitempty"`
}

// httpURI is the endpoint of an HTTP destination, or "" for another kind.
func (d *triggerDestination) httpURI() string {
	if d.CloudFunction != "" || d.CloudRun != nil || d.HTTPEndpoint == nil {
		return ""
	}

	return d.HTTPEndpoint.URI
}

// httpDestination is an HTTP endpoint destination.
type httpDestination struct {
	URI string `json:"uri,omitempty"`
}

// eventFilter is the Eventarc EventFilter shape the server handler serializes
// into the driver rule's EventPattern (a JSON array). Redefined here for the
// same reason as triggerDestination.
type eventFilter struct {
	Attribute string `json:"attribute,omitempty"`
	Operator  string `json:"operator,omitempty"`
	Value     string `json:"value,omitempty"`
}

// cloudEventEnvelope is the structured-mode CloudEvents 1.0 JSON delivered to a
// Cloud Function destination, whose in-process invoke carries a payload and no
// headers. HTTP destinations get binary mode instead.
type cloudEventEnvelope struct {
	SpecVersion string          `json:"specversion"`
	ID          string          `json:"id"`
	Source      string          `json:"source,omitempty"`
	Type        string          `json:"type,omitempty"`
	Subject     string          `json:"subject,omitempty"`
	Time        string          `json:"time,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
}

// dispatchEvent delivers a stored event to every ENABLED trigger on the same
// bus whose eventFilters match it. Best-effort: a nil peer, an unparseable
// destination, or a failing delivery is swallowed so a publish never fails. An
// HTTP endpoint gets the event after the publish returned.
func (m *Mock) dispatchEvent(ctx context.Context, bd *busData, event *ebdriver.Event) {
	for _, rd := range bd.rules.All() {
		dctx, dest := matchRule(ctx, &rd.rule, event)
		if dest == nil {
			continue
		}

		if uri := dest.httpURI(); uri != "" {
			m.queueHTTP(dctx, rd.rule.Name, uri, event)

			continue
		}

		m.dispatchDestination(dctx, m.busProject(bd), dest, event)
	}
}

// deliverRule delivers event to the rule's destination when it matches,
// reporting whether the event is done with: delivered, filtered out, or past
// the recursion limit. Only a destination that fails reports false.
func (m *Mock) deliverRule(ctx context.Context, bd *busData, rule *ebdriver.Rule, event *ebdriver.Event) bool {
	dctx, dest := matchRule(ctx, rule, event)

	return dest == nil || m.dispatchDestination(dctx, m.busProject(bd), dest, event)
}

// busProject is the project of the triggers on bd.
func (m *Mock) busProject(bd *busData) string {
	return cmp.Or(bd.info.Scope.Project, m.opts.ProjectID)
}

// matchRule returns the destination rule sends event to and the context to
// deliver it with. The destination is nil when the rule is disabled, filters
// the event out or has none, or when event is past the recursion limit.
func matchRule(ctx context.Context, rule *ebdriver.Rule, event *ebdriver.Event) (context.Context, *triggerDestination) {
	depth := recursionguard.Depth(ctx)
	if rule.State != defaultTriggerState || depth >= recursionguard.MaxDepth ||
		!eventMatchesFilters(event, decodeFilters(rule.EventPattern)) {
		return ctx, nil
	}

	return recursionguard.WithDepth(ctx, depth+1), decodeDestination(rule.Targets)
}

// DeliverToTrigger delivers an event from a trigger's own transport (its
// Pub/Sub subscription) to that trigger's destination, reporting whether the
// destination accepted it, which acks the message. The transport calls it on
// its own workers, so it waits for the destination. An event for a trigger that is gone is dropped.
func (m *Mock) DeliverToTrigger(ctx context.Context, bus, trigger string, event *ebdriver.Event) bool {
	bd, ok := m.buses.Get(bus)
	if !ok {
		return true
	}

	rd, ok := bd.rules.Get(trigger)
	if !ok {
		return true
	}

	m.stamp(event)
	m.emitMetric(ctx, metricEventCount, 1, map[string]string{metricDimChannel: bus})

	return m.deliverRule(ctx, bd, &rd.rule, event)
}

// MatchingTriggers lists the enabled triggers whose eventFilters match event,
// for a Google source (such as Cloud Storage) that routes events to them.
func (m *Mock) MatchingTriggers(_ context.Context, event *ebdriver.Event) []ebdriver.EventarcTriggerRef {
	var out []ebdriver.EventarcTriggerRef

	for _, bd := range m.buses.SortedValues() {
		for _, rd := range bd.rules.SortedValues() {
			filters := decodeFilters(rd.rule.EventPattern)
			if rd.rule.State == defaultTriggerState && len(filters) > 0 && eventMatchesFilters(event, filters) {
				out = append(out, ebdriver.EventarcTriggerRef{Bus: bd.info.Name, Name: rd.rule.Name})
			}
		}
	}

	return out
}

func (m *Mock) stamp(event *ebdriver.Event) {
	if event.Time.IsZero() {
		event.Time = m.opts.Clock.Now()
	}

	if event.ID == "" {
		event.ID = generateEventID(event, event.Time)
	}
}

// dispatchDestination routes one event to the destination of a trigger in
// project, reporting whether it was accepted. A nil peer, and the GKE and
// Workflows destinations, which have no runtime to receive the event, count as
// accepted.
func (m *Mock) dispatchDestination(
	ctx context.Context, project string, dest *triggerDestination, event *ebdriver.Event,
) bool {
	switch {
	case dest.CloudFunction != "":
		return m.deliverFunction(ctx, lastSegment(dest.CloudFunction), event)
	case dest.CloudRun != nil && dest.CloudRun.Service != "":
		return m.deliverCloudRun(ctx, project, dest.CloudRun, event)
	case dest.httpURI() != "":
		return m.deliverHTTP(ctx, httpDelivery(ctx, dest.httpURI(), event))
	default:
		return true
	}
}

func (m *Mock) deliverFunction(ctx context.Context, name string, event *ebdriver.Event) bool {
	if m.functions == nil || name == "" {
		return true
	}

	out, err := m.functions.Invoke(ctx, sdrv.InvokeInput{
		FunctionName: name,
		Payload:      renderCloudEvent(event),
		InvokeType:   "Event",
	})

	return err == nil && (out == nil || out.Error == "")
}

// CloudRunServiceName is the full name of the Cloud Run service a trigger in
// project addresses; Eventarc reaches only services of the trigger's project. A
// destination that names no region keeps the bare id.
func CloudRunServiceName(project, region, service string) string {
	if region == "" || strings.Contains(service, "/") {
		return service
	}

	return "projects/" + project + "/locations/" + region + "/services/" + service
}

func (m *Mock) deliverCloudRun(
	ctx context.Context, project string, dest *cloudRunDestination, event *ebdriver.Event,
) bool {
	if m.cloudRun == nil {
		return true
	}

	header, body := binaryCloudEvent(ctx, event)

	reqPath := normalizePath(dest.Path)
	if reqPath == "" {
		reqPath = "/"
	}

	name := CloudRunServiceName(project, dest.Region, dest.Service)

	// A trigger reaches only its own project, also by a full or a bare name.
	// A qualified name that is not a service name is not read as a bare id.
	switch {
	case !strings.Contains(name, "/"):
		ctx = scope.WithProject(ctx, project)
	case !isServiceName(name) || !strings.HasPrefix(name, "projects/"+project+"/"):
		return false
	}

	// Eventarc calls the default URL, so disabling it stops delivery. See
	// https://cloud.google.com/run/docs/securing/ingress#disable-url.
	if svc, err := m.cloudRun.GetTriggerService(ctx, project, dest.Region, dest.Service); err != nil || svc.Settings.DefaultURIDisabled {
		return false
	}

	resp, err := m.cloudRun.Invoke(ctx, name, crdriver.InvokeRequest{
		Method: outbound.MethodPost, Path: reqPath, Headers: header, Body: body,
	})

	return err == nil && resp != nil && outbound.Response{Status: resp.StatusCode}.OK()
}

// The fixed parts of a resource name.
const (
	projectsPart  = "projects"
	locationsPart = "locations"
)

// isServiceName reports whether name is
// projects/{project}/locations/{location}/services/{service}.
func isServiceName(name string) bool {
	const nameParts = 6

	p := strings.Split(name, "/")

	return len(p) == nameParts && p[0] == projectsPart && p[2] == locationsPart && p[4] == "services" &&
		p[1] != "" && p[3] != "" && p[5] != ""
}

// binaryCloudEvent renders event in the CloudEvents binary content mode Eventarc
// delivers over HTTP: the attributes as ce- headers and the data as the body.
func binaryCloudEvent(ctx context.Context, event *ebdriver.Event) (header outbound.Header, body []byte) {
	header = outbound.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("Ce-Specversion", cloudEventSpecVersion)
	header.Set("Ce-Id", event.ID)
	header.Set("Ce-Type", event.DetailType)
	header.Set("Ce-Source", event.Source)
	header.Set(recursionguard.DepthHeader, strconv.Itoa(recursionguard.Depth(ctx)))

	if event.Subject != "" {
		header.Set("Ce-Subject", event.Subject)
	}

	if !event.Time.IsZero() {
		header.Set("Ce-Time", event.Time.UTC().Format(time.RFC3339Nano))
	}

	return header, []byte(event.Detail)
}

// httpDelivery is the POST that carries event to an HTTP endpoint.
func httpDelivery(ctx context.Context, uri string, event *ebdriver.Event) outbound.Request {
	header, body := binaryCloudEvent(ctx, event)

	return outbound.Request{Method: outbound.MethodPost, URL: uri, Header: header, Body: body}
}

// deliverHTTP sends an HTTP endpoint delivery, bounded by deliveryTimeout,
// reporting whether the endpoint answered 2xx.
func (m *Mock) deliverHTTP(ctx context.Context, r outbound.Request) bool {
	resp, err := m.httpClient.Do(ctx, r)

	return err == nil && resp.OK()
}

// queueHTTP queues the delivery of a published event to an HTTP endpoint.
// Eventarc has no metric for an event it gave up on, so a full queue is logged.
func (m *Mock) queueHTTP(ctx context.Context, trigger, uri string, event *ebdriver.Event) {
	r := httpDelivery(ctx, uri, event)

	if !m.deliveries.Submit(func(ctx context.Context) { m.deliverHTTP(ctx, r) }) {
		slog.Warn("eventarc delivery dropped: the delivery queue is full or closed", "trigger", trigger)
	}
}

// Close stops the HTTP endpoint deliveries: queued ones are dropped and the
// ones in flight are canceled.
func (m *Mock) Close() error {
	return m.deliveries.Close()
}

// renderCloudEvent builds the structured CloudEvents 1.0 envelope delivered to a
// destination.
func renderCloudEvent(event *ebdriver.Event) []byte {
	env := cloudEventEnvelope{
		SpecVersion: cloudEventSpecVersion,
		ID:          event.ID,
		Source:      event.Source,
		Type:        event.DetailType,
		Subject:     event.Subject,
	}

	if !event.Time.IsZero() {
		env.Time = event.Time.UTC().Format(time.RFC3339Nano)
	}

	if event.Detail != "" && json.Valid([]byte(event.Detail)) {
		env.Data = json.RawMessage(event.Detail)
	}

	body, err := json.Marshal(env)
	if err != nil {
		return []byte("{}")
	}

	return body
}

// eventMatchesFilters reports whether the event satisfies every eventFilter
// (AND semantics, matching real Eventarc). An empty filter set matches all
// events.
func eventMatchesFilters(event *ebdriver.Event, filters []eventFilter) bool {
	for i := range filters {
		if filters[i].Attribute == "" {
			continue
		}

		got, ok := eventAttribute(event, filters[i].Attribute)
		if !ok || !filterMatches(&filters[i], got) {
			return false
		}
	}

	return true
}

func filterMatches(f *eventFilter, got string) bool {
	if f.Operator == ebdriver.EventarcMatchPathPattern {
		return MatchPathPattern(f.Value, got)
	}

	return got == f.Value
}

// MatchPathPattern reports whether value matches an Eventarc path pattern: "*"
// in a segment matches within that segment, "{name}" matches one segment and
// "**" matches any number of segments, including none.
func MatchPathPattern(pattern, value string) bool {
	return matchSegments(strings.Split(strings.Trim(pattern, "/"), "/"), strings.Split(strings.Trim(value, "/"), "/"))
}

func matchSegments(pat, val []string) bool {
	if len(pat) == 0 {
		return len(val) == 0
	}

	if pat[0] == "**" {
		for i := 0; i <= len(val); i++ {
			if matchSegments(pat[1:], val[i:]) {
				return true
			}
		}

		return false
	}

	if len(val) == 0 || !matchSegment(pat[0], val[0]) {
		return false
	}

	return matchSegments(pat[1:], val[1:])
}

func matchSegment(pat, seg string) bool {
	if strings.HasPrefix(pat, "{") && strings.HasSuffix(pat, "}") {
		return true
	}

	ok, err := path.Match(pat, seg)

	return err == nil && ok
}

// eventAttribute resolves a CloudEvent attribute value from the event. The core
// attributes come from the event's own fields; any other attribute is looked up
// as a top-level string field of the event's data (Detail).
func eventAttribute(event *ebdriver.Event, attr string) (string, bool) {
	switch attr {
	case "type":
		return event.DetailType, event.DetailType != ""
	case "source":
		return event.Source, event.Source != ""
	case "subject":
		return event.Subject, event.Subject != ""
	}

	return detailStringField(event.Detail, attr)
}

// detailStringField extracts a top-level string field from a JSON object.
func detailStringField(detail, key string) (string, bool) {
	if detail == "" {
		return "", false
	}

	var obj map[string]any
	if err := json.Unmarshal([]byte(detail), &obj); err != nil {
		return "", false
	}

	if v, ok := obj[key].(string); ok {
		return v, true
	}

	return "", false
}

// decodeFilters deserializes the trigger's eventFilters from the rule's
// EventPattern. Returns nil when the pattern is empty or not the Eventarc
// filter-array shape.
func decodeFilters(pattern string) []eventFilter {
	if pattern == "" {
		return nil
	}

	var filters []eventFilter
	if err := json.Unmarshal([]byte(pattern), &filters); err != nil {
		return nil
	}

	return filters
}

// decodeDestination reconstructs a trigger's destination from the driver rule's
// targets. Returns nil when no destination target is stored.
func decodeDestination(targets []ebdriver.Target) *triggerDestination {
	for i := range targets {
		if targets[i].ID != destinationTargetID || targets[i].Input == "" {
			continue
		}

		var dest triggerDestination
		if err := json.Unmarshal([]byte(targets[i].Input), &dest); err != nil {
			return nil
		}

		return &dest
	}

	return nil
}

// lastSegment returns the trailing path segment of a resource name (or the input
// itself when it has no "/").
func lastSegment(name string) string {
	trimmed := strings.TrimRight(name, "/")
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[i+1:]
	}

	return trimmed
}

// normalizePath ensures a destination path is a leading-slash suffix (or empty).
func normalizePath(path string) string {
	if path == "" || path == "/" {
		return ""
	}

	if !strings.HasPrefix(path, "/") {
		return "/" + path
	}

	return path
}
