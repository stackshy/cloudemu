// Package loganalytics provides an in-memory mock implementation of Azure Log Analytics.
package loganalytics

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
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

// Mock is an in-memory mock implementation of Azure Log Analytics.
type Mock struct {
	containers.Reporter

	groups     *memstore.Store[*logGroup]
	arm        *ARMState
	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, logGroupName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.OperationalInsights/workspaces",
			MetricName: name,
			Value:      value,
			Unit:       metricUnit(name),
			Dimensions: map[string]string{"logGroupName": logGroupName},
			Timestamp:  now,
		})
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// metricUnit is the Azure Monitor unit of a workspace metric. IngestedBytes is
// Bytes. IngestedEvents is a Count.
func metricUnit(name string) string {
	if name == "IngestedBytes" {
		return "Bytes"
	}

	return "Count"
}

// New creates a new Log Analytics mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		groups: memstore.New[*logGroup](counted),
		arm:    NewARMState(counted),
		opts:   opts,
	}
}

// CreateLogGroup creates a new Log Analytics workspace.
func (m *Mock) CreateLogGroup(_ context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "log group name is required")
	}

	key := m.groupKey(cfg.Scope, cfg.Name)
	if m.groups.Has(key) {
		return nil, errors.Newf(errors.AlreadyExists, "log group %q already exists", cfg.Name)
	}

	retentionDays := cfg.RetentionDays
	if retentionDays == 0 {
		retentionDays = defaultRetentionDays
	}

	rg := cfg.Scope.ResourceGroup
	if rg == "" {
		rg = "rg-default"
	}
	sub := cfg.Scope.Subscription
	if sub == "" {
		sub = m.opts.AccountID
	}
	resourceID := idgen.AzureID(sub, rg, "Microsoft.OperationalInsights", "workspaces", cfg.Name)

	tags := make(map[string]string, len(cfg.Tags))
	for k, v := range cfg.Tags {
		tags[k] = v
	}

	info := driver.LogGroupInfo{
		Name:          cfg.Name,
		Scope:         cfg.Scope,
		ResourceID:    resourceID,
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

	m.groups.Set(key, g)

	result := info

	return &result, nil
}

// DeleteLogGroup deletes a Log Analytics workspace by name.
func (m *Mock) DeleteLogGroup(ctx context.Context, name string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.workspaceID(name))

	key, _, ok := m.find(name)
	if !ok || !m.groups.Delete(key) {
		return errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	return nil
}

// DeleteLogGroupScoped deletes the workspace of that name in the given
// subscription and resource group, leaving same-named workspaces in other
// resource groups untouched.
func (m *Mock) DeleteLogGroupScoped(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.OperationalInsights/workspaces", name)

	if !m.groups.Delete(m.groupKey(scope.Scope{Subscription: subscription, ResourceGroup: resourceGroup}, name)) {
		return errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	return nil
}

// GetLogGroup retrieves information about a Log Analytics workspace.
func (m *Mock) GetLogGroup(_ context.Context, name string) (*driver.LogGroupInfo, error) {
	_, g, ok := m.find(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	result := g.Clone().info

	return &result, nil
}

// GetLogGroupScoped returns the workspace of that name in the given
// subscription and resource group. Workspace names are unique per resource
// group, so the same name elsewhere is a different workspace.
func (m *Mock) GetLogGroupScoped(_ context.Context, subscription, resourceGroup, name string) (*driver.LogGroupInfo, error) {
	g, ok := m.groups.Get(m.groupKey(scope.Scope{Subscription: subscription, ResourceGroup: resourceGroup}, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	result := g.Clone().info

	return &result, nil
}

// groupKey is the store key of a workspace: subscription, resource group and
// name, since the same workspace name may live in several resource groups. A
// group created without a subscription is filed under the provider's own.
func (m *Mock) groupKey(sc scope.Scope, name string) string {
	sub := sc.Subscription
	if sub == "" {
		sub = m.opts.AccountID
	}

	return strings.ToLower(sub) + "/" + strings.ToLower(sc.ResourceGroup) + "/" + name
}

// find resolves a workspace by name alone, for the portable logging calls that
// carry no scope. A group created without scope is tried first; otherwise the
// first match in key order wins, so the choice is stable.
func (m *Mock) find(name string) (string, *logGroup, bool) {
	key := m.groupKey(scope.Scope{}, name)
	if g, ok := m.groups.Get(key); ok {
		return key, g, true
	}

	matches := m.groups.Filter(func(_ string, g *logGroup) bool { return g.info.Name == name })
	if len(matches) == 0 {
		return "", nil, false
	}

	keys := slices.Sorted(maps.Keys(matches))

	return keys[0], matches[keys[0]], true
}

// ListLogGroups lists all Log Analytics workspaces.
func (m *Mock) ListLogGroups(_ context.Context, filter scope.Scope) ([]driver.LogGroupInfo, error) {
	all := m.groups.SortedValues()

	groups := make([]driver.LogGroupInfo, 0, len(all))
	for _, g := range all {
		if !g.info.Scope.Matches(filter) {
			continue
		}

		groups = append(groups, g.Clone().info)
	}

	return groups, nil
}

// CreateLogStream creates a new log stream in a workspace.
func (m *Mock) CreateLogStream(_ context.Context, logGroup, streamName string) (*driver.LogStreamInfo, error) {
	_, g, ok := m.find(logGroup)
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

	g.streams.Set(streamName, s)

	result := info

	return &result, nil
}

// DeleteLogStream deletes a log stream from a workspace.
func (m *Mock) DeleteLogStream(_ context.Context, logGroup, streamName string) error {
	_, g, ok := m.find(logGroup)
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if !g.streams.Delete(streamName) {
		return errors.Newf(errors.NotFound, "log stream %q not found in group %q", streamName, logGroup)
	}

	return nil
}

// ListLogStreams lists all log streams in a workspace.
func (m *Mock) ListLogStreams(_ context.Context, logGroup string) ([]driver.LogStreamInfo, error) {
	_, g, ok := m.find(logGroup)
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
	key, g, ok := m.find(groupName)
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

	_, _ = m.groups.Mutate(key, func(p **logGroup) error {
		(*p).info.StoredBytes += totalBytes

		return nil
	})

	m.emitMetric(ctx, groupName, map[string]float64{
		"IngestedEvents": float64(len(events)), "IngestedBytes": float64(totalBytes),
	})

	return nil
}

// GetLogEvents retrieves log events matching the query.
func (m *Mock) GetLogEvents(_ context.Context, input *driver.LogQueryInput) ([]driver.LogEvent, error) {
	_, g, ok := m.find(input.LogGroup)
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
	_ context.Context,
	input *driver.FilterLogEventsInput,
) ([]driver.FilteredLogEvent, error) {
	_, g, ok := m.find(input.LogGroup)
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
	_ context.Context,
	cfg *driver.MetricFilterConfig,
) error {
	_, g, ok := m.find(cfg.LogGroup)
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
	_ context.Context,
	logGroup, filterName string,
) error {
	_, g, ok := m.find(logGroup)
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
	_ context.Context,
	logGroup string,
) ([]driver.MetricFilterInfo, error) {
	_, g, ok := m.find(logGroup)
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

// PutSubscriptionFilter stores a subscription filter on a log group. Azure Log
// Analytics has no native cross-service log-event streaming; the CRUD is
// implemented so the shared driver interface is satisfied and portable callers
// can round-trip filters, but no delivery is performed.
func (m *Mock) PutSubscriptionFilter(_ context.Context, cfg *driver.SubscriptionFilterConfig) error {
	_, g, ok := m.find(cfg.LogGroup)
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
func (m *Mock) DeleteSubscriptionFilter(_ context.Context, logGroup, filterName string) error {
	_, g, ok := m.find(logGroup)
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
func (m *Mock) DescribeSubscriptionFilters(_ context.Context, logGroup string) ([]driver.SubscriptionFilterInfo, error) {
	_, g, ok := m.find(logGroup)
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
func (m *Mock) UpdateLogGroup(_ context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	key, _, _ := m.find(cfg.Name)
	if !cfg.Scope.IsZero() {
		key = m.groupKey(cfg.Scope, cfg.Name)
	}

	var result driver.LogGroupInfo

	found, _ := m.groups.Mutate(key, func(p **logGroup) error {
		g := *p

		if cfg.RetentionDays != 0 {
			g.info.RetentionDays = cfg.RetentionDays
		}

		if cfg.Tags != nil {
			g.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			g.info.Scope = cfg.Scope
		}

		result = g.Clone().info

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", cfg.Name)
	}

	return &result, nil
}
