package cloudlogging

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Documented Cloud Logging limits (cloud.google.com/logging/quotas).
const (
	maxEntryBytes      = 256 << 10
	maxRequestBytes    = 10 << 20
	maxLabels          = 64
	maxLabelKeyBytes   = 512
	maxLabelValueBytes = 64 << 10
	maxLogIDLength     = 511
	maxFutureSkew      = 24 * time.Hour
	maxResourceNames   = 100
	defaultPageSize    = 50
	maxPageSize        = 1000
)

const (
	// defaultStream is the implicit stream an entries:write lands in; Cloud
	// Logging has no streams but the portable driver needs one.
	defaultStream = "default"
	insertIDBytes = 16

	// ellipsis ends a truncated label key or value.
	ellipsis = "..."

	cloudFunctionsLog = "cloudfunctions.googleapis.com/cloud-functions"

	labelProjectID = "project_id"

	orderAsc  = "timestamp asc"
	orderDesc = "timestamp desc"
)

var logIDPattern = regexp.MustCompile(`^[A-Za-z0-9/_\-.]+$`)

// entryEnvelope is the JSON form of an entry's structured fields, stored in the
// portable LogEvent message so they survive a write and a snapshot.
type entryEnvelope struct {
	Text           *string           `json:"t,omitempty"`
	JSONPayload    map[string]any    `json:"j,omitempty"`
	ProtoPayload   map[string]any    `json:"p,omitempty"`
	HTTPRequest    map[string]any    `json:"h,omitempty"`
	Operation      map[string]any    `json:"o,omitempty"`
	SourceLocation map[string]any    `json:"sl,omitempty"`
	Split          map[string]any    `json:"sp,omitempty"`
	Severity       string            `json:"s,omitempty"`
	InsertID       string            `json:"i,omitempty"`
	Labels         map[string]string `json:"l,omitempty"`
	ResourceType   string            `json:"rt,omitempty"`
	ResourceLabels map[string]string `json:"rl,omitempty"`
	Trace          string            `json:"tr,omitempty"`
	SpanID         string            `json:"si,omitempty"`
	TraceSampled   bool              `json:"ts,omitempty"`
}

// envelopePrefix marks a message that carries an envelope; any other message is
// a plain textPayload.
const envelopePrefix = "\x00cloudemu-log\x00"

func encodeEntry(e *driver.GCPLogEntry) (string, error) {
	env := entryEnvelope{
		JSONPayload: e.JSONPayload, ProtoPayload: e.ProtoPayload,
		HTTPRequest: e.HTTPRequest, Operation: e.Operation, SourceLocation: e.SourceLocation,
		Split: e.Split, Severity: e.Severity, InsertID: e.InsertID, Labels: e.Labels,
		Trace: e.Trace, SpanID: e.SpanID, TraceSampled: e.TraceSampled,
	}
	if e.TextPayloadSet || e.TextPayload != "" {
		env.Text = &e.TextPayload
	}

	if e.Resource != nil {
		env.ResourceType, env.ResourceLabels = e.Resource.Type, e.Resource.Labels
	}

	b, err := json.Marshal(env)
	if err != nil {
		return "", errors.Newf(errors.InvalidArgument, "invalid log entry: %v", err)
	}

	return envelopePrefix + string(b), nil
}

func decodeEntry(msg string, out *driver.GCPLogEntry) {
	var env entryEnvelope

	raw, ok := strings.CutPrefix(msg, envelopePrefix)
	if !ok || json.Unmarshal([]byte(raw), &env) != nil {
		out.TextPayload = msg
		return
	}

	if env.Text != nil {
		out.TextPayload, out.TextPayloadSet = *env.Text, true
	}

	out.JSONPayload, out.ProtoPayload = env.JSONPayload, env.ProtoPayload
	out.HTTPRequest, out.Operation, out.SourceLocation = env.HTTPRequest, env.Operation, env.SourceLocation
	out.Split, out.Severity, out.InsertID, out.Labels = env.Split, env.Severity, env.InsertID, env.Labels
	out.Trace, out.SpanID, out.TraceSampled = env.Trace, env.SpanID, env.TraceSampled

	if env.ResourceType != "" || len(env.ResourceLabels) > 0 {
		out.Resource = &driver.MonitoredResource{Type: env.ResourceType, Labels: env.ResourceLabels}
	}
}

// pendingEntry is a validated entry and where it is stored.
type pendingEntry struct {
	parent, logID string
	entry         driver.GCPLogEntry
}

// RecordAuditEntry stores one Cloud Audit Log entry of a served request.
//
//cloudemu:nointercept the sink the server reports every request to; no Cloud Logging operation
func (m *Mock) RecordAuditEntry(ctx context.Context, e *driver.GCPLogEntry) error {
	return m.writeEntries(ctx, &driver.WriteEntriesRequest{Entries: []driver.GCPLogEntry{*e}}, nil)
}

// WriteEntries validates and stores a batch of a caller. An entry for a
// project that does not exist is a bad entry: it refuses the whole batch, or
// with PartialSuccess only itself.
func (m *Mock) WriteEntries(ctx context.Context, req *driver.WriteEntriesRequest) error {
	return m.writeEntries(ctx, req, m.checkProjects(ctx, req))
}

// writeEntries validates and stores a batch. Without PartialSuccess one bad
// entry rejects the whole request. refused holds the entries already turned
// down, by index. The audit log writes here too, also for the call that deletes
// its own project.
func (m *Mock) writeEntries(ctx context.Context, req *driver.WriteEntriesRequest, refused map[int]error) error {
	if req.SizeBytes > maxRequestBytes {
		return errors.Newf(errors.InvalidArgument,
			"Request payload size exceeds the limit: %d bytes.", maxRequestBytes)
	}

	if err := checkPayloads(req.Entries); err != nil {
		return err
	}

	now := m.opts.Clock.Now().UTC()
	valid, failed, first := prepareEntries(req, refused, now)

	if first != nil && (!req.PartialSuccess || len(valid) == 0) {
		return first
	}

	if !req.DryRun {
		if err := m.store(ctx, valid, now); err != nil {
			return err
		}
	}

	if first != nil {
		return errors.WithDetail(first, driver.EntryFailures{Entries: failed})
	}

	return nil
}

// checkPayloads rejects an entry with more than one payload. The payload is a
// protobuf oneof, so such a request does not parse and fails as a whole, also
// with PartialSuccess.
func checkPayloads(entries []driver.GCPLogEntry) error {
	for i := range entries {
		e := &entries[i]
		set := e.TextPayloadSet || e.TextPayload != ""

		for _, p := range []struct {
			field   string
			present bool
		}{
			{"jsonPayload", e.JSONPayload != nil},
			{"protoPayload", e.ProtoPayload != nil},
		} {
			if p.present && set {
				return errors.Newf(errors.InvalidArgument,
					"Invalid value at 'entries[%d]' (oneof), oneof field 'payload' is already set. Cannot set '%s'", i, p.field)
			}

			set = set || p.present
		}
	}

	return nil
}

// prepareEntries splits a batch into storable entries and per index errors.
// first is the error of the first bad entry.
func prepareEntries(
	req *driver.WriteEntriesRequest, refused map[int]error, now time.Time,
) (valid []pendingEntry, failed map[int]error, first error) {
	valid = make([]pendingEntry, 0, len(req.Entries))
	failed = map[int]error{}

	for i := range req.Entries {
		var p pendingEntry

		err := refused[i]
		if err == nil {
			p, err = prepareEntry(req, i, now)
		}

		if err == nil {
			valid = append(valid, p)
			continue
		}

		failed[i] = err

		if first == nil {
			first = err
		}
	}

	return valid, failed, first
}

// prepareEntry applies request defaults to entry i and validates it.
func prepareEntry(req *driver.WriteEntriesRequest, i int, now time.Time) (pendingEntry, error) {
	e := req.Entries[i]

	if e.LogName == "" {
		e.LogName = req.LogName
	}

	parent, logID, ok := splitLogName(e.LogName)
	if !ok || len(logID) > maxLogIDLength || !logIDPattern.MatchString(logID) {
		return pendingEntry{}, errors.Newf(errors.InvalidArgument, "Log name %q is invalid.", e.LogName)
	}

	if e.Resource == nil {
		e.Resource = req.Resource
	}

	e.Labels = mergeLabels(req.Labels, e.Labels)

	if err := checkEntry(&e, now); err != nil {
		return pendingEntry{}, err
	}

	e.LogName = logName(parent, logID)

	if e.Timestamp.IsZero() {
		e.Timestamp = now
	}

	if e.InsertID == "" {
		e.InsertID = newInsertID()
	}

	e.ReceiveTimestamp = now

	return pendingEntry{parent: parent, logID: logID, entry: e}, nil
}

func checkEntry(e *driver.GCPLogEntry, now time.Time) error {
	if e.Severity != "" {
		rank, ok := severityRank(e.Severity)
		if !ok {
			return errors.Newf(errors.InvalidArgument, "Invalid value for severity: %q", e.Severity)
		}

		e.Severity = severityName(rank)
	}

	if len(e.Labels) > maxLabels {
		return errors.Newf(errors.InvalidArgument, "Log entry has %d labels; the maximum is %d.", len(e.Labels), maxLabels)
	}

	e.Labels = truncateLabels(e.Labels)

	if e.Timestamp.After(now.Add(maxFutureSkew)) {
		return errors.Newf(errors.InvalidArgument,
			"Log entry timestamp %s is more than 1 day in the future.", e.Timestamp.UTC().Format(time.RFC3339))
	}

	b, err := json.Marshal(e)
	if err != nil {
		return errors.Newf(errors.InvalidArgument, "invalid log entry: %v", err)
	}

	if len(b) > maxEntryBytes {
		return errors.Newf(errors.InvalidArgument,
			"Log entry with size %d bytes exceeds maximum size of %d bytes.", len(b), maxEntryBytes)
	}

	return nil
}

// severityName is the enum name of a severity rank; DEFAULT is left unset.
func severityName(rank int) string {
	names := severityNames()
	i := min(max(rank/severityStep, 0), len(names)-1)

	if i == 0 {
		return ""
	}

	return names[i]
}

// mergeLabels overlays entry labels on request labels (the entry wins).
func mergeLabels(base, override map[string]string) map[string]string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}

	out := make(map[string]string, len(base)+len(override))

	for k, v := range base {
		out[k] = v
	}

	for k, v := range override {
		out[k] = v
	}

	return out
}

// truncateLabels cuts oversized keys and values to the limit, ellipsis
// included, as Cloud Logging does.
func truncateLabels(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	cut := func(s string, n int) string {
		suffix := ""
		if len(s) > n {
			s, suffix = s[:n-len(ellipsis)], ellipsis
		}

		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}

		return s + suffix
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[cut(k, maxLabelKeyBytes)] = cut(v, maxLabelValueBytes)
	}

	return out
}

func newInsertID() string {
	b := make([]byte, insertIDBytes)
	_, _ = rand.Read(b) // never fails

	return hex.EncodeToString(b)
}

// store routes each entry through the parent's sinks and keeps the ones at
// least one log bucket accepts.
func (m *Mock) store(ctx context.Context, pending []pendingEntry, now time.Time) error {
	byLog := map[string][]driver.LogEvent{}
	order := []string{}

	for i := range pending {
		p := &pending[i]
		if !m.stored(p.parent, &p.entry) {
			continue
		}

		msg, err := encodeEntry(&p.entry)
		if err != nil {
			return err
		}

		key := scope.Key(storeProject(p.parent), p.logID)
		if _, ok := byLog[key]; !ok {
			order = append(order, key)
		}

		byLog[key] = append(byLog[key], driver.LogEvent{Timestamp: p.entry.Timestamp, IngestionTime: now, Message: msg})
	}

	for _, key := range order {
		project, logID, _ := scope.Split(key)
		if err := m.appendEvents(scope.WithProject(ctx, project), logID, byLog[key]); err != nil {
			return err
		}
	}

	return nil
}

// appendEvents creates the log on first write and appends to it.
func (m *Mock) appendEvents(ctx context.Context, logID string, events []driver.LogEvent) error {
	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: logID}); err != nil && !errors.IsAlreadyExists(err) {
		return err
	}

	if _, err := m.CreateLogStream(ctx, logID, defaultStream); err != nil && !errors.IsAlreadyExists(err) {
		return err
	}

	return m.PutLogEvents(ctx, logID, defaultStream, events)
}

// ListEntries returns one page of the entries matching the request.
func (m *Mock) ListEntries(ctx context.Context, req *driver.ListEntriesRequest) ([]driver.GCPLogEntry, string, error) {
	views, err := m.parseResourceNames(req.ResourceNames)
	if err != nil {
		return nil, "", err
	}

	filter, err := parseFilter(req.Filter)
	if err != nil {
		return nil, "", err
	}

	desc, err := parseOrder(req.OrderBy)
	if err != nil {
		return nil, "", err
	}

	start, size, err := pageBounds(req.PageSize, req.PageToken)
	if err != nil {
		return nil, "", err
	}

	out := []driver.GCPLogEntry{}

	for i := range views {
		entries, err := m.entriesOf(ctx, &views[i], filter)
		if err != nil {
			return nil, "", err
		}

		out = append(out, entries...)
	}

	slices.SortStableFunc(out, func(a, b driver.GCPLogEntry) int {
		if desc {
			return b.Timestamp.Compare(a.Timestamp)
		}

		return a.Timestamp.Compare(b.Timestamp)
	})

	start = min(start, len(out))
	if start+size >= len(out) {
		return out[start:], "", nil
	}

	return out[start : start+size], base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(start + size))), nil
}

func parseOrder(orderBy string) (desc bool, err error) {
	switch strings.ToLower(strings.Join(strings.Fields(orderBy), " ")) {
	case "", "timestamp", orderAsc:
		return false, nil
	case orderDesc:
		return true, nil
	default:
		return false, errors.Newf(errors.InvalidArgument,
			"order_by %q is invalid; use %q or %q", orderBy, orderAsc, orderDesc)
	}
}

func pageBounds(pageSize int, token string) (start, size int, err error) {
	if pageSize < 0 {
		return 0, 0, errors.New(errors.InvalidArgument, "page_size must be non-negative")
	}

	size = pageSize
	if size == 0 {
		size = defaultPageSize
	}

	size = min(size, maxPageSize)

	if token == "" {
		return 0, size, nil
	}

	b, err := base64.StdEncoding.DecodeString(token)
	if err == nil {
		start, err = strconv.Atoi(string(b))
	}

	if err != nil || start < 0 {
		return 0, 0, errors.New(errors.InvalidArgument, "page_token is invalid")
	}

	return start, size, nil
}

// listTarget is one resource name of an entries:list request: a parent, or a
// view of one of its buckets.
type listTarget struct {
	parent string
	bucket string
	view   node
}

func (m *Mock) parseResourceNames(names []string) ([]listTarget, error) {
	if len(names) == 0 {
		return nil, errors.New(errors.InvalidArgument, "resource_names is required")
	}

	if len(names) > maxResourceNames {
		return nil, errors.Newf(errors.InvalidArgument, "at most %d resource names are allowed", maxResourceNames)
	}

	out := make([]listTarget, 0, len(names))

	for _, name := range names {
		t, err := m.parseResourceName(name)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, nil
}

func (m *Mock) parseResourceName(name string) (listTarget, error) {
	const (
		parentSegments = 2
		viewSegments   = 8
	)

	parts := strings.Split(name, "/")
	invalid := errors.Newf(errors.InvalidArgument, "Invalid resource name: %q", name)

	if len(parts) < parentSegments || !parentKind(parts[0]) || parts[1] == "" {
		return listTarget{}, invalid
	}

	t := listTarget{parent: parentOf(parts[0], parts[1])}

	switch {
	case len(parts) == parentSegments:
		return t, nil
	case len(parts) != viewSegments || parts[2] != "locations" || parts[4] != "buckets" || parts[6] != "views":
		return listTarget{}, invalid
	}

	v, err := m.getView(t.parent, parts[3], parts[5], parts[7])
	if err != nil {
		return listTarget{}, err
	}

	t.bucket = parts[5]
	t.view, err = parseFilter(v.Filter)

	return t, err
}

// entriesOf reads the matching entries of one target, dropping the ones older
// than the retention period.
func (m *Mock) entriesOf(ctx context.Context, t *listTarget, filter node) ([]driver.GCPLogEntry, error) {
	ctx = parentContext(ctx, t.parent)

	groups, err := m.ListLogGroups(ctx, scope.Scope{})
	if err != nil {
		return nil, err
	}

	var out []driver.GCPLogEntry

	for i := range groups {
		g, ok := m.groups.Get(m.gkey(ctx, groups[i].Name))
		if !ok {
			continue
		}

		out = append(out, m.matching(t, g, filter)...)
	}

	return out, nil
}

func (m *Mock) matching(t *listTarget, g *logGroup, filter node) []driver.GCPLogEntry {
	cutoff := m.opts.Clock.Now().AddDate(0, 0, -m.retentionDays(t.parent, g))

	var out []driver.GCPLogEntry

	for _, s := range g.streams.SortedValues() {
		events, stream := s.events, s.info.Name

		for i := range events {
			if events[i].Timestamp.Before(cutoff) {
				continue
			}

			e := toEntry(t.parent, g.info.Name, stream, i, &events[i])
			r := newRecord(&e)

			if t.bucket != "" && !m.inBucket(t.parent, t.bucket, r) {
				continue
			}

			if (t.view == nil || t.view.match(r)) && (filter == nil || filter.match(r)) {
				out = append(out, e)
			}
		}
	}

	return out
}

// retentionDays is how long entries of log g stay readable.
func (m *Mock) retentionDays(parent string, g *logGroup) int {
	id := defaultBucketID
	if requiredLog(g.info.Name) {
		id = requiredBucketID
	}

	if b, ok := m.buckets.Get(bucketKey(parent, globalLocation, id)); ok {
		return int(b.RetentionDays)
	}

	if requiredLog(g.info.Name) {
		return requiredBucketRetentionDays
	}

	return g.info.RetentionDays
}

// toEntry rebuilds a LogEntry from a stored event. Events appended through the
// portable API carry only text, so their insertId is derived from position.
func toEntry(parent, logID, stream string, index int, ev *driver.LogEvent) driver.GCPLogEntry {
	e := driver.GCPLogEntry{
		LogName:          logName(parent, logID),
		Timestamp:        ev.Timestamp.UTC(),
		ReceiveTimestamp: ev.IngestionTime.UTC(),
	}

	decodeEntry(ev.Message, &e)

	if ev.IngestionTime.IsZero() {
		e.ReceiveTimestamp = e.Timestamp
	}

	if e.InsertID == "" {
		h := fnv.New64a()
		_, _ = fmt.Fprintf(h, "%s|%s|%d|%d", e.LogName, stream, index, ev.Timestamp.UnixNano())
		e.InsertID = strconv.FormatUint(h.Sum64(), 36)
	}

	if e.Resource == nil {
		e.Resource = defaultResource(parent, logID, stream)
	}

	return e
}

// defaultResource is "global", or cloud_function for the invocation logs Cloud
// Functions writes with the function name as the stream.
func defaultResource(parent, logID, stream string) *driver.MonitoredResource {
	if logID == cloudFunctionsLog && stream != defaultStream {
		return &driver.MonitoredResource{
			Type:   "cloud_function",
			Labels: map[string]string{labelProjectID: parent, "function_name": stream},
		}
	}

	return &driver.MonitoredResource{Type: "global", Labels: map[string]string{labelProjectID: parent}}
}

// ListLogNames returns the names of the parent's logs.
func (m *Mock) ListLogNames(ctx context.Context, parent string) ([]string, error) {
	groups, err := m.ListLogGroups(parentContext(ctx, parent), scope.Scope{})
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(groups))
	for i := range groups {
		out = append(out, logName(parent, groups[i].Name))
	}

	return out, nil
}

// DeleteLog removes every entry of a log.
func (m *Mock) DeleteLog(ctx context.Context, parent, logID string) error {
	err := m.DeleteLogGroup(parentContext(ctx, parent), logID)
	if errors.IsNotFound(err) {
		return errors.Newf(errors.NotFound, "Log %s not found.", logName(parent, logID))
	}

	return err
}
