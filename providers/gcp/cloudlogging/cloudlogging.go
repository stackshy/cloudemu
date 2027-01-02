// Package cloudlogging provides an in-memory mock implementation of GCP Cloud Logging.
package cloudlogging

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultRetentionDays = 30
	defaultLogLimit      = 100
)

// Compile-time check that Mock implements driver.Logging.
var _ driver.Logging = (*Mock)(nil)

type logStream struct {
	info driver.LogStreamInfo
	// events is append-only: a writer appends past the length every published
	// copy sees, so clones share the array.
	events []driver.LogEvent //clonegen:share
}

type logGroup struct {
	info          driver.LogGroupInfo
	streams       *memstore.Store[*logStream]                     //clonegen:share
	metricFilters *memstore.Store[*driver.MetricFilterInfo]       //clonegen:share
	subFilters    *memstore.Store[*driver.SubscriptionFilterInfo] //clonegen:share
}

// Mock is an in-memory mock implementation of GCP Cloud Logging.
type Mock struct {
	groups     *memstore.Store[*logGroup]
	opts       *config.Options
	monitoring mondriver.Monitoring

	// sinks and metrics back the GCP-only resource surfaces (export sinks and
	// log-based metrics). They are keyed by "{project}/{name}" so a single mock
	// can hold resources for more than one project.
	sinks   *memstore.Store[*driver.LogSink]
	metrics *memstore.Store[*driver.LogBasedMetric]

	// buckets backs the GCP-only projects.locations.buckets surface, keyed by
	// "{project}/{location}/{name}".
	buckets *memstore.Store[*driver.LogBucket]
	// views backs bucket views, keyed by "{project}/{location}/{bucket}/{name}".
	views *memstore.Store[*driver.LogView]

	projectNumber func(project string) string
	projects      scope.Containers // nil accepts every project

	// filters caches parsed sink and view filters by their text.
	filters sync.Map

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	data := []mondriver.MetricDatum{
		{
			Namespace:  "logging.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       metricUnit(metricName),
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// metricUnit is the Cloud Monitoring unit of a logging metric. byte_count is
// in bytes ("By"). The request count is unit "1".
func metricUnit(name string) string {
	if name == "byte_count" {
		return "By"
	}

	return "1"
}

// New creates a new Cloud Logging mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:  writes,
		groups:  memstore.New[*logGroup](counted),
		opts:    opts,
		sinks:   memstore.New[*driver.LogSink](counted),
		metrics: memstore.New[*driver.LogBasedMetric](counted),
		buckets: memstore.New[*driver.LogBucket](counted),
		views:   memstore.New[*driver.LogView](counted),
	}
}

// CreateLogGroup creates a new Cloud Logging log bucket.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateLogGroup(ctx context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "log group name is required")
	}

	if m.groups.Has(m.gkey(ctx, cfg.Name)) {
		return nil, errors.Newf(errors.AlreadyExists, "log group %q already exists", cfg.Name)
	}

	retentionDays := cfg.RetentionDays
	if retentionDays == 0 {
		retentionDays = defaultRetentionDays
	}

	selfLink := idgen.GCPID(m.project(ctx), "logs", cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	// The log's project rides in its Scope so a snapshot keeps it.
	sc := cfg.Scope
	sc.Project = m.project(ctx)

	info := driver.LogGroupInfo{
		Name:          cfg.Name,
		Scope:         sc,
		ResourceID:    selfLink,
		RetentionDays: retentionDays,
		CreatedAt:     m.opts.Clock.Now().UTC().Format(time.RFC3339),
		StoredBytes:   0,
		Tags:          tags,
	}

	g := &logGroup{
		info:          info,
		streams:       memstore.New[*logStream](memstore.WithCounter(m.writes)),
		metricFilters: memstore.New[*driver.MetricFilterInfo](memstore.WithCounter(m.writes)),
		subFilters:    memstore.New[*driver.SubscriptionFilterInfo](memstore.WithCounter(m.writes)),
	}

	if !m.groups.SetIfAbsent(m.gkey(ctx, cfg.Name), g) {
		return nil, errors.Newf(errors.AlreadyExists, "log group %q already exists", cfg.Name)
	}

	result := info

	return &result, nil
}

// DeleteLogGroup deletes a Cloud Logging log bucket by name.
func (m *Mock) DeleteLogGroup(ctx context.Context, name string) error {
	if !m.groups.Delete(m.gkey(ctx, name)) {
		return errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	return nil
}

// GetLogGroup retrieves information about a Cloud Logging log bucket.
func (m *Mock) GetLogGroup(ctx context.Context, name string) (*driver.LogGroupInfo, error) {
	g, ok := m.groups.Get(m.gkey(ctx, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	result := g.Clone().info

	return &result, nil
}

// ListLogGroups lists the logs of the request project, or of every project
// under scope.AllProjects.
func (m *Mock) ListLogGroups(ctx context.Context, filter scope.Scope) ([]driver.LogGroupInfo, error) {
	keys := m.groups.Keys()
	sort.Strings(keys)

	project, every := m.project(ctx), scope.IsAllProjects(ctx)
	groups := make([]driver.LogGroupInfo, 0, len(keys))

	for _, key := range keys {
		g, ok := m.groups.Get(key)
		if !ok || !g.info.Scope.Matches(filter) {
			continue
		}

		if p, _, _ := scope.Split(key); !every && p != project {
			continue
		}

		groups = append(groups, g.Clone().info)
	}

	return groups, nil
}

// project is the request project, or the default project when none is stamped.
func (m *Mock) project(ctx context.Context) string {
	return scope.ProjectOr(ctx, m.opts.ProjectID)
}

// gkey is the store key of log name in the request project.
func (m *Mock) gkey(ctx context.Context, name string) string {
	return scope.Key(m.project(ctx), name)
}

// CreateLogStream creates a new log stream in a log bucket.
func (m *Mock) CreateLogStream(ctx context.Context, logGroup, streamName string) (*driver.LogStreamInfo, error) {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if streamName == "" {
		return nil, errors.New(errors.InvalidArgument, "stream name is required")
	}

	if g.streams.Has(streamName) {
		return nil, errors.Newf(errors.AlreadyExists, "log stream %q already exists in group %q", streamName, logGroup)
	}

	info := driver.LogStreamInfo{
		Name:      streamName,
		CreatedAt: m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}

	s := &logStream{
		info:   info,
		events: make([]driver.LogEvent, 0),
	}

	if !g.streams.SetIfAbsent(streamName, s) {
		return nil, errors.Newf(errors.AlreadyExists, "log stream %q already exists in group %q", streamName, logGroup)
	}

	result := info

	return &result, nil
}

// DeleteLogStream deletes a log stream from a log bucket.
func (m *Mock) DeleteLogStream(ctx context.Context, logGroup, streamName string) error {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if !g.streams.Delete(streamName) {
		return errors.Newf(errors.NotFound, "log stream %q not found in group %q", streamName, logGroup)
	}

	return nil
}

// ListLogStreams lists all log streams in a log bucket.
func (m *Mock) ListLogStreams(ctx context.Context, logGroup string) ([]driver.LogStreamInfo, error) {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	all := g.streams.SortedValues()

	streams := make([]driver.LogStreamInfo, 0, len(all))

	for _, s := range all {
		streams = append(streams, s.info)
	}

	return streams, nil
}

// PutLogEvents writes log events to a stream.
func (m *Mock) PutLogEvents(ctx context.Context, groupName, streamName string, events []driver.LogEvent) error {
	g, ok := m.groups.Get(m.gkey(ctx, groupName))
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", groupName)
	}

	found, _ := g.streams.Mutate(streamName, func(p **logStream) error {
		s := *p
		s.events = append(s.events, events...)

		if len(events) > 0 {
			s.info.LastEvent = events[len(events)-1].Timestamp.UTC().Format(time.RFC3339)
		}

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "log stream %q not found in group %q", streamName, groupName)
	}

	var totalBytes int64
	for _, e := range events {
		totalBytes += int64(len(e.Message))
	}

	_, _ = m.groups.Mutate(m.gkey(ctx, groupName), func(p **logGroup) error {
		(*p).info.StoredBytes += totalBytes

		return nil
	})

	dims := map[string]string{"log_group": groupName}
	m.emitMetric(ctx, "api/request_count", 1, dims)
	m.emitMetric(ctx, "byte_count", float64(totalBytes), dims)

	return nil
}

// GetLogEvents retrieves log events matching the query.
func (m *Mock) GetLogEvents(ctx context.Context, input *driver.LogQueryInput) ([]driver.LogEvent, error) {
	g, ok := m.groups.Get(m.gkey(ctx, input.LogGroup))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", input.LogGroup)
	}

	limit := input.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}

	retentionCutoff := m.opts.Clock.Now().AddDate(0, 0, -g.info.RetentionDays)

	var results []driver.LogEvent

	if input.LogStream != "" {
		events := m.getStreamEvents(g, input.LogStream, input, retentionCutoff)
		results = append(results, events...)
	} else {
		all := g.streams.All()
		for _, s := range all {
			events := m.filterEvents(s, input, retentionCutoff)
			results = append(results, events...)
		}
	}

	if len(results) > limit {
		results = results[:limit]
	}

	if results == nil {
		results = []driver.LogEvent{}
	}

	return results, nil
}

func (m *Mock) getStreamEvents(g *logGroup, streamName string, input *driver.LogQueryInput, retentionCutoff time.Time) []driver.LogEvent {
	s, ok := g.streams.Get(streamName)
	if !ok {
		return nil
	}

	return m.filterEvents(s, input, retentionCutoff)
}

func (*Mock) filterEvents(
	s *logStream,
	input *driver.LogQueryInput,
	retentionCutoff time.Time,
) []driver.LogEvent {
	var results []driver.LogEvent

	for _, e := range s.events {
		if !retentionCutoff.IsZero() && e.Timestamp.Before(retentionCutoff) {
			continue
		}

		if !input.StartTime.IsZero() && e.Timestamp.Before(input.StartTime) {
			continue
		}

		if !input.EndTime.IsZero() && e.Timestamp.After(input.EndTime) {
			continue
		}

		if input.Pattern != "" && !strings.Contains(e.Message, input.Pattern) {
			continue
		}

		results = append(results, e)
	}

	return results
}

// FilterLogEvents filters log events across streams using a pattern.
func (m *Mock) FilterLogEvents(
	ctx context.Context,
	input *driver.FilterLogEventsInput,
) ([]driver.FilteredLogEvent, error) {
	g, ok := m.groups.Get(m.gkey(ctx, input.LogGroup))
	if !ok {
		return nil, errors.Newf(
			errors.NotFound, "log group %q not found", input.LogGroup,
		)
	}

	limit := input.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}

	var results []driver.FilteredLogEvent

	if input.LogStream != "" {
		results = m.filterStreamEvents(g, input.LogStream, input)
	} else {
		for name, s := range g.streams.All() {
			events := m.matchEvents(s, name, input)
			results = append(results, events...)
		}
	}

	if len(results) > limit {
		results = results[:limit]
	}

	if results == nil {
		results = []driver.FilteredLogEvent{}
	}

	return results, nil
}

func (m *Mock) filterStreamEvents(
	g *logGroup,
	streamName string,
	input *driver.FilterLogEventsInput,
) []driver.FilteredLogEvent {
	s, ok := g.streams.Get(streamName)
	if !ok {
		return nil
	}

	return m.matchEvents(s, streamName, input)
}

func (*Mock) matchEvents(
	s *logStream,
	streamName string,
	input *driver.FilterLogEventsInput,
) []driver.FilteredLogEvent {
	var results []driver.FilteredLogEvent

	for _, e := range s.events {
		if !input.StartTime.IsZero() && e.Timestamp.Before(input.StartTime) {
			continue
		}

		if !input.EndTime.IsZero() && e.Timestamp.After(input.EndTime) {
			continue
		}

		if input.FilterPattern != "" &&
			!strings.Contains(e.Message, input.FilterPattern) {
			continue
		}

		results = append(results, driver.FilteredLogEvent{
			LogStream: streamName,
			Timestamp: e.Timestamp,
			Message:   e.Message,
		})
	}

	return results
}

// PutMetricFilter creates or updates a metric filter for a log group.
func (m *Mock) PutMetricFilter(
	ctx context.Context,
	cfg *driver.MetricFilterConfig,
) error {
	g, ok := m.groups.Get(m.gkey(ctx, cfg.LogGroup))
	if !ok {
		return errors.Newf(
			errors.NotFound, "log group %q not found", cfg.LogGroup,
		)
	}

	if cfg.Name == "" {
		return errors.New(
			errors.InvalidArgument, "metric filter name is required",
		)
	}

	info := &driver.MetricFilterInfo{
		Name:            cfg.Name,
		LogGroup:        cfg.LogGroup,
		FilterPattern:   cfg.FilterPattern,
		MetricName:      cfg.MetricName,
		MetricNamespace: cfg.MetricNamespace,
		MetricValue:     cfg.MetricValue,
		CreatedAt:       m.opts.Clock.Now().UTC(),
	}

	g.metricFilters.Set(cfg.Name, info)

	return nil
}

// DeleteMetricFilter deletes a metric filter from a log group.
func (m *Mock) DeleteMetricFilter(
	ctx context.Context,
	logGroup, filterName string,
) error {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return errors.Newf(
			errors.NotFound, "log group %q not found", logGroup,
		)
	}

	if !g.metricFilters.Delete(filterName) {
		return errors.Newf(
			errors.NotFound,
			"metric filter %q not found in group %q",
			filterName, logGroup,
		)
	}

	return nil
}

// DescribeMetricFilters lists all metric filters for a log group.
func (m *Mock) DescribeMetricFilters(
	ctx context.Context,
	logGroup string,
) ([]driver.MetricFilterInfo, error) {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return nil, errors.Newf(
			errors.NotFound, "log group %q not found", logGroup,
		)
	}

	all := g.metricFilters.All()
	results := make([]driver.MetricFilterInfo, 0, len(all))

	for _, mf := range all {
		results = append(results, *mf)
	}

	return results, nil
}

// PutSubscriptionFilter stores a subscription filter on a log group. GCP Cloud
// Logging has no native cross-service log-event streaming equivalent; the CRUD
// is implemented so the shared driver interface is satisfied and portable
// callers can round-trip filters, but no delivery is performed.
func (m *Mock) PutSubscriptionFilter(ctx context.Context, cfg *driver.SubscriptionFilterConfig) error {
	g, ok := m.groups.Get(m.gkey(ctx, cfg.LogGroup))
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", cfg.LogGroup)
	}

	if cfg.Name == "" {
		return errors.New(errors.InvalidArgument, "subscription filter name is required")
	}

	g.subFilters.Set(cfg.Name, &driver.SubscriptionFilterInfo{
		Name:           cfg.Name,
		LogGroup:       cfg.LogGroup,
		FilterPattern:  cfg.FilterPattern,
		DestinationARN: cfg.DestinationARN,
		RoleARN:        cfg.RoleARN,
		Distribution:   cfg.Distribution,
		CreatedAt:      m.opts.Clock.Now().UTC(),
	})

	return nil
}

// DeleteSubscriptionFilter removes a subscription filter from a log group.
func (m *Mock) DeleteSubscriptionFilter(ctx context.Context, logGroup, filterName string) error {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if !g.subFilters.Delete(filterName) {
		return errors.Newf(errors.NotFound,
			"subscription filter %q not found in group %q", filterName, logGroup)
	}

	return nil
}

// DescribeSubscriptionFilters lists all subscription filters for a log group.
func (m *Mock) DescribeSubscriptionFilters(ctx context.Context, logGroup string) ([]driver.SubscriptionFilterInfo, error) {
	g, ok := m.groups.Get(m.gkey(ctx, logGroup))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	all := g.subFilters.SortedValues()
	results := make([]driver.SubscriptionFilterInfo, 0, len(all))

	for _, sf := range all {
		results = append(results, *sf)
	}

	return results, nil
}

// UpdateLogGroup replaces the mutable fields of an existing log group, using
// ARM CreateOrUpdate-on-existing semantics (retention and tags come from
// the request; identity and CreatedAt are preserved).
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateLogGroup(ctx context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	var result driver.LogGroupInfo

	found, _ := m.groups.Mutate(m.gkey(ctx, cfg.Name), func(p **logGroup) error {
		g := *p

		if cfg.RetentionDays != 0 {
			g.info.RetentionDays = cfg.RetentionDays
		}

		if cfg.Tags != nil {
			g.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			project := g.info.Scope.Project
			g.info.Scope = cfg.Scope
			g.info.Scope.Project = project
		}

		result = g.Clone().info

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", cfg.Name)
	}

	return &result, nil
}
