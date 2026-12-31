// Package cloudwatchlogs provides an in-memory mock implementation of AWS CloudWatch Logs.
package cloudwatchlogs

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatchlogs/filterpattern"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const defaultLogLimit = 100

// Compile-time checks that Mock implements driver.Logging and the
// CloudWatch Logs-only driver.AWSLogging surface.
var (
	_ driver.Logging    = (*Mock)(nil)
	_ driver.AWSLogging = (*Mock)(nil)
)

// logStream is one stored stream. It is never edited in place: writers go
// through the group's streams.Mutate.
type logStream struct {
	info driver.LogStreamInfo
	// events is kept in timestamp order. An in-order batch is appended past
	// the length every published copy sees, so clones share the array; an
	// out-of-order batch builds a new array.
	events []driver.LogEvent //clonegen:share
	// uploads counts accepted PutLogEvents calls; it seeds the (deprecated,
	// ignored-on-input) nextSequenceToken so the token changes per upload.
	uploads uint64
}

type logGroup struct {
	info          driver.LogGroupInfo
	kmsKeyID      string
	class         string
	streams       *memstore.Store[*logStream]                     //clonegen:share
	metricFilters *memstore.Store[*driver.MetricFilterInfo]       //clonegen:share
	subFilters    *memstore.Store[*driver.SubscriptionFilterInfo] //clonegen:share
	// dataProtection is the group's data protection policy, nil when unset.
	// A policy is replaced whole, never edited.
	dataProtection *groupPolicy //clonegen:share
}

// LambdaInvoker asynchronously invokes a Lambda function by ARN with a
// CloudWatch Logs subscription-event payload. The Lambda mock satisfies this,
// enabling real subscription-filter delivery to Lambda destinations.
type LambdaInvoker interface {
	InvokeExternal(ctx context.Context, functionARN string, payload []byte) error
}

// Mock is an in-memory mock implementation of the AWS CloudWatch Logs service.
type Mock struct {
	groups     *memstore.Store[*logGroup]
	opts       *config.Options
	monitoring mondriver.Monitoring
	lambda     LambdaInvoker
	keys       KeyResolver
	queries    *memstore.Store[queryRecord]
	// exports holds export tasks; exportStore is the S3 they write to.
	exports     *memstore.Store[exportTask]
	exportStore ExportStore

	// queryResultKmsKey is the account-wide key associated with Logs Insights
	// query results (AssociateKmsKey on the query-result resource).
	queryResultKmsKey string
	// accountPolicies holds account policies by type and name, under mu.
	accountPolicies map[string]*accountPolicy
	// periods holds each metric filter's per-period default-value state,
	// keyed by filterPeriodKey.
	periods map[string]filterPeriod
	mu      sync.RWMutex
	// admitMu makes StartQuery's concurrent-query count and its insert one
	// step. Settling only moves queries out of Running, so it needs no lock.
	admitMu sync.Mutex
	// exportMu makes the one-active-export-task check and the insert one
	// step, and serializes claiming tasks for writing. It is never held
	// across an S3 call.
	exportMu sync.Mutex
	// liveTails holds the running Live Tail sessions by ID, under liveTailMu.
	// Sessions are ephemeral and never persisted.
	liveTails  map[string]*liveTail
	liveTailMu sync.Mutex
	// sessions runs the Live Tail sessions, one worker each and none waiting,
	// so its size is the session quota. Close and Restore end them.
	sessions *lifecycle.Pool
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// SetLambdaInvoker wires the Lambda backend so subscription filters with a
// Lambda destination invoke the mapped function on matching PutLogEvents.
func (m *Mock) SetLambdaInvoker(i LambdaInvoker) {
	m.lambda = i
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, unit string, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "AWS/Logs", MetricName: metricName, Value: value, Unit: unit,
		Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

// New creates a new CloudWatch Logs mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		groups:  memstore.New[*logGroup](),
		queries: memstore.New[queryRecord](),
		exports: memstore.New[exportTask](),
		opts:    opts,
		periods: map[string]filterPeriod{},

		accountPolicies: map[string]*accountPolicy{},
		liveTails:       map[string]*liveTail{},
		sessions:        lifecycle.NewPool(opts, "cloudwatchlogs live tail", maxLiveTailSessions, 0, lifecycle.ReadOnly()),
	}
}

// CreateLogGroup creates a new CloudWatch log group in the STANDARD class
// with no KMS key.
func (m *Mock) CreateLogGroup(ctx context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	g, err := m.CreateAWSLogGroup(ctx, &cfg, driver.AWSLogGroupOptions{})
	if err != nil {
		return nil, err
	}

	return &g.LogGroupInfo, nil
}

// DeleteLogGroup deletes a CloudWatch log group by name.
func (m *Mock) DeleteLogGroup(_ context.Context, name string) error {
	if !m.groups.Delete(name) {
		return errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	return nil
}

// GetLogGroup retrieves information about a CloudWatch log group.
func (m *Mock) GetLogGroup(_ context.Context, name string) (*driver.LogGroupInfo, error) {
	g, ok := m.groups.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", name)
	}

	result := g.info

	return &result, nil
}

// ListLogGroups lists all CloudWatch log groups.
func (m *Mock) ListLogGroups(_ context.Context, filter scope.Scope) ([]driver.LogGroupInfo, error) {
	all := m.groups.SortedValues()

	groups := make([]driver.LogGroupInfo, 0, len(all))
	for _, g := range all {
		if !g.info.Scope.Matches(filter) {
			continue
		}
		groups = append(groups, g.info)
	}

	return groups, nil
}

// CreateLogStream creates a new log stream in a log group.
func (m *Mock) CreateLogStream(_ context.Context, logGroup, streamName string) (*driver.LogStreamInfo, error) {
	g, ok := m.groups.Get(logGroup)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if err := validateLogStreamName(streamName); err != nil {
		return nil, err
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

// DeleteLogStream deletes a log stream from a log group.
func (m *Mock) DeleteLogStream(_ context.Context, logGroup, streamName string) error {
	g, ok := m.groups.Get(logGroup)
	if !ok {
		return errors.Newf(errors.NotFound, "log group %q not found", logGroup)
	}

	if !g.streams.Delete(streamName) {
		return errors.Newf(errors.NotFound, "log stream %q not found in group %q", streamName, logGroup)
	}

	return nil
}

// ListLogStreams lists all log streams in a log group.
func (m *Mock) ListLogStreams(_ context.Context, logGroup string) ([]driver.LogStreamInfo, error) {
	g, ok := m.groups.Get(logGroup)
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

// PutLogEvents writes log events to a stream. Events outside the ingest
// window are dropped exactly as PutLogEventsWithResult drops them; the
// rejection details are discarded.
func (m *Mock) PutLogEvents(ctx context.Context, groupName, streamName string, events []driver.LogEvent) error {
	_, err := m.PutLogEventsWithResult(ctx, groupName, streamName, events)

	return err
}

// GetLogEvents retrieves log events matching the query. Events masked by a
// data protection policy come back masked.
func (m *Mock) GetLogEvents(ctx context.Context, input *driver.LogQueryInput) ([]driver.LogEvent, error) {
	return m.GetAWSLogEvents(ctx, input, false)
}

// GetAWSLogEvents is GetLogEvents with the unmask flag.
func (m *Mock) GetAWSLogEvents(_ context.Context, input *driver.LogQueryInput, unmask bool) ([]driver.LogEvent, error) {
	g, ok := m.groups.Get(input.LogGroup)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", input.LogGroup)
	}

	m.purgeExpired(input.LogGroup, g)

	limit := input.Limit
	if limit == 0 {
		limit = defaultLogLimit
	}

	var results []driver.LogEvent

	if input.LogStream != "" {
		s, ok := g.streams.Get(input.LogStream)
		if !ok {
			return nil, errors.Newf(errors.NotFound, "log stream %q not found in group %q", input.LogStream, input.LogGroup)
		}

		results = append(results, m.filterEvents(s, input, unmask)...)
	} else {
		for _, s := range g.streams.SortedValues() {
			events := m.filterEvents(s, input, unmask)
			results = append(results, events...)
		}

		sortLogEventsAscending(results)
	}

	// A negative limit means "no cap" — the wire handler fetches the full
	// ordered set and paginates it itself.
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}

	if results == nil {
		results = []driver.LogEvent{}
	}

	return results, nil
}

// sortLogEventsAscending orders log events by timestamp ascending, keeping the
// relative order of equal-timestamp events (their ingestion order) stable —
// matching how CloudWatch Logs returns events in timestamp order.
func sortLogEventsAscending(events []driver.LogEvent) {
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].Timestamp.Before(events[j].Timestamp)
	})
}

func (*Mock) filterEvents(
	s *logStream,
	input *driver.LogQueryInput,
	unmask bool,
) []driver.LogEvent {
	var results []driver.LogEvent

	for i := range s.events {
		e := &s.events[i]
		if !input.StartTime.IsZero() && e.Timestamp.Before(input.StartTime) {
			continue
		}

		if !input.EndTime.IsZero() && e.Timestamp.After(input.EndTime) {
			continue
		}

		if input.Pattern != "" && !strings.Contains(e.Message, input.Pattern) {
			continue
		}

		results = append(results, eventView(e, unmask))
	}

	return results
}

// FilterLogEvents filters log events across streams using a pattern. Events
// masked by a data protection policy come back masked.
func (m *Mock) FilterLogEvents(
	ctx context.Context,
	input *driver.FilterLogEventsInput,
) ([]driver.FilteredLogEvent, error) {
	return m.FilterAWSLogEvents(ctx, input, false)
}

// FilterAWSLogEvents is FilterLogEvents with the unmask flag. The pattern
// matches the stored (masked) text either way.
func (m *Mock) FilterAWSLogEvents(
	_ context.Context,
	input *driver.FilterLogEventsInput,
	unmask bool,
) ([]driver.FilteredLogEvent, error) {
	if len(input.LogStreamNames) > 0 && input.LogStreamNamePrefix != "" {
		return nil, errors.New(errors.InvalidArgument, "logStreamNames and logStreamNamePrefix are mutually exclusive")
	}

	g, ok := m.groups.Get(input.LogGroup)
	if !ok {
		return nil, errors.Newf(
			errors.NotFound, "log group %q not found", input.LogGroup,
		)
	}

	pattern, err := filterpattern.Parse(input.FilterPattern)
	if err != nil {
		return nil, err
	}

	m.purgeExpired(input.LogGroup, g)

	limit := input.Limit
	if limit == 0 {
		limit = defaultLogLimit
	}

	var results []driver.FilteredLogEvent

	if input.LogStream != "" {
		results = m.filterStreamEvents(g, input.LogStream, input, pattern, unmask)
	} else {
		for name, s := range g.streams.All() {
			if !streamSelected(name, input) {
				continue
			}

			results = append(results, m.matchEvents(s, name, input, pattern, unmask)...)
		}

		// CloudWatch Logs interleaves matches across streams in ascending
		// timestamp order; sort by (timestamp, stream) so the result is both
		// time-ordered and deterministic run-to-run regardless of the random
		// map-iteration order above. Ties break on stream name.
		sort.SliceStable(results, func(i, j int) bool {
			if !results[i].Timestamp.Equal(results[j].Timestamp) {
				return results[i].Timestamp.Before(results[j].Timestamp)
			}

			return results[i].LogStream < results[j].LogStream
		})
	}

	// A negative limit means "no cap" — the wire handler fetches the full
	// ordered set and paginates it itself.
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}

	if results == nil {
		results = []driver.FilteredLogEvent{}
	}

	return results, nil
}

// streamSelected reports whether a search over all streams reads this one.
func streamSelected(name string, input *driver.FilterLogEventsInput) bool {
	if len(input.LogStreamNames) > 0 {
		return slices.Contains(input.LogStreamNames, name)
	}

	return strings.HasPrefix(name, input.LogStreamNamePrefix)
}

func (m *Mock) filterStreamEvents(
	g *logGroup,
	streamName string,
	input *driver.FilterLogEventsInput,
	pattern *filterpattern.Pattern,
	unmask bool,
) []driver.FilteredLogEvent {
	s, ok := g.streams.Get(streamName)
	if !ok {
		return nil
	}

	return m.matchEvents(s, streamName, input, pattern, unmask)
}

func (*Mock) matchEvents(
	s *logStream,
	streamName string,
	input *driver.FilterLogEventsInput,
	pattern *filterpattern.Pattern,
	unmask bool,
) []driver.FilteredLogEvent {
	var results []driver.FilteredLogEvent

	for i := range s.events {
		e := &s.events[i]
		if !input.StartTime.IsZero() && e.Timestamp.Before(input.StartTime) {
			continue
		}

		if !input.EndTime.IsZero() && e.Timestamp.After(input.EndTime) {
			continue
		}

		if !pattern.Match(e.Message) {
			continue
		}

		results = append(results, driver.FilteredLogEvent{
			LogStream:     streamName,
			Timestamp:     e.Timestamp,
			IngestionTime: e.IngestionTime,
			Message:       eventView(e, unmask).Message,
		})
	}

	return results
}

// DeleteMetricFilter deletes a metric filter from a log group.
func (m *Mock) DeleteMetricFilter(
	_ context.Context,
	logGroup, filterName string,
) error {
	g, ok := m.groups.Get(logGroup)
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

// UpdateLogGroup replaces the mutable fields of an existing log group —
// ARM CreateOrUpdate-on-existing semantics (retention and tags come from
// the request; identity and CreatedAt are preserved).
func (m *Mock) UpdateLogGroup(_ context.Context, cfg driver.LogGroupConfig) (*driver.LogGroupInfo, error) {
	var result driver.LogGroupInfo

	err := m.editGroup(cfg.Name, func(g *logGroup) error {
		if cfg.RetentionDays != 0 {
			g.info.RetentionDays = cfg.RetentionDays
		}

		if cfg.Tags != nil {
			g.info.Tags = maps.Clone(cfg.Tags)
		}

		if !cfg.Scope.IsZero() {
			g.info.Scope = cfg.Scope
		}

		result = g.info
		result.Tags = maps.Clone(g.info.Tags)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &result, nil
}

// The largest page of each list operation.
const (
	maxListLogGroupsLimit         = 1000
	maxDescribeMetricFiltersLimit = 50
	maxDescribeQueries            = 1000
	maxDescribeExportTasks        = 50
)

// checkPageSize refuses a page size outside 1 to limit. 0 is the default size.
func checkPageSize(member string, size, limit int) error {
	if size >= 0 && size <= limit {
		return nil
	}

	return errors.Newf(errors.InvalidArgument, "1 validation error detected: Value at '%s' failed to satisfy constraint: "+
		"Member must have value between 1 and %d", member, limit)
}
