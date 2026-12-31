package librarytest

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	loggingdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Integration Tests: Logging (AWS CloudWatch Logs, Azure Log Analytics, GCP Cloud Logging)
func TestAWSCloudWatchLogsOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testLoggingWithDriver(t, ctx, p.CloudWatchLogs)
}

func TestAzureLogAnalyticsOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testLoggingWithDriver(t, ctx, p.LogAnalytics)
}

func TestGCPCloudLoggingOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testLoggingWithDriver(t, ctx, p.CloudLogging)
}

func testLoggingWithDriver(t *testing.T, ctx context.Context, d loggingdriver.Logging) {
	t.Helper()

	// Create log group
	groupInfo, err := d.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{
		Name:          "app-logs",
		RetentionDays: 7,
	})
	if err != nil {
		t.Fatalf("CreateLogGroup: %v", err)
	}
	if groupInfo.Name != "app-logs" {
		t.Errorf("expected name 'app-logs', got %q", groupInfo.Name)
	}
	if groupInfo.ResourceID == "" {
		t.Error("expected non-empty ResourceID")
	}
	if groupInfo.RetentionDays != 7 {
		t.Errorf("expected retention 7, got %d", groupInfo.RetentionDays)
	}

	// Create log stream
	streamInfo, err := d.CreateLogStream(ctx, "app-logs", "web-server")
	if err != nil {
		t.Fatalf("CreateLogStream: %v", err)
	}
	if streamInfo.Name != "web-server" {
		t.Errorf("expected 'web-server', got %q", streamInfo.Name)
	}

	// Put log events
	now := time.Now()
	events := []loggingdriver.LogEvent{
		{Timestamp: now.Add(-2 * time.Hour), Message: "Starting server"},
		{Timestamp: now.Add(-time.Hour), Message: "Request received: GET /api/health"},
		{Timestamp: now, Message: "Error: connection timeout"},
	}
	if err := d.PutLogEvents(ctx, "app-logs", "web-server", events); err != nil {
		t.Fatalf("PutLogEvents: %v", err)
	}

	// Get all events
	allEvents, err := d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
		LogGroup: "app-logs",
	})
	if err != nil {
		t.Fatalf("GetLogEvents (all): %v", err)
	}
	if len(allEvents) != 3 {
		t.Errorf("expected 3 events, got %d", len(allEvents))
	}

	// Get events from specific stream
	streamEvents, err := d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
		LogGroup:  "app-logs",
		LogStream: "web-server",
	})
	if err != nil {
		t.Fatalf("GetLogEvents (stream): %v", err)
	}
	if len(streamEvents) != 3 {
		t.Errorf("expected 3 events from stream, got %d", len(streamEvents))
	}

	// Filter by pattern
	errorEvents, err := d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
		LogGroup: "app-logs",
		Pattern:  "Error",
	})
	if err != nil {
		t.Fatalf("GetLogEvents (pattern): %v", err)
	}
	if len(errorEvents) != 1 {
		t.Errorf("expected 1 error event, got %d", len(errorEvents))
	}

	// Filter by time range
	recentEvents, err := d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
		LogGroup:  "app-logs",
		StartTime: now.Add(-90 * time.Minute),
		EndTime:   now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("GetLogEvents (time range): %v", err)
	}
	if len(recentEvents) != 2 {
		t.Errorf("expected 2 recent events, got %d", len(recentEvents))
	}

	// List log streams
	streams, err := d.ListLogStreams(ctx, "app-logs")
	if err != nil {
		t.Fatalf("ListLogStreams: %v", err)
	}
	if len(streams) != 1 {
		t.Errorf("expected 1 stream, got %d", len(streams))
	}

	// List log groups
	groups, err := d.ListLogGroups(ctx, scope.Scope{})
	if err != nil {
		t.Fatalf("ListLogGroups: %v", err)
	}
	if len(groups) != 1 {
		t.Errorf("expected 1 group, got %d", len(groups))
	}

	// Delete stream
	if err := d.DeleteLogStream(ctx, "app-logs", "web-server"); err != nil {
		t.Fatalf("DeleteLogStream: %v", err)
	}

	// Delete group
	if err := d.DeleteLogGroup(ctx, "app-logs"); err != nil {
		t.Fatalf("DeleteLogGroup: %v", err)
	}
	_, err = d.GetLogGroup(ctx, "app-logs")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

// Integration Tests: FilterLogEvents and MetricFilters
func TestFilterLogEventsAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testFilterLogEvents(t, ctx, p.CloudWatchLogs)
}

func TestFilterLogEventsAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testFilterLogEvents(t, ctx, p.LogAnalytics)
}

func TestFilterLogEventsGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testFilterLogEvents(t, ctx, p.CloudLogging)
}

func testFilterLogEvents(
	t *testing.T,
	ctx context.Context,
	d loggingdriver.Logging,
) {
	t.Helper()

	_, err := d.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{
		Name: "filter-test",
	})
	if err != nil {
		t.Fatalf("CreateLogGroup: %v", err)
	}

	_, err = d.CreateLogStream(ctx, "filter-test", "stream-a")
	if err != nil {
		t.Fatalf("CreateLogStream (a): %v", err)
	}

	_, err = d.CreateLogStream(ctx, "filter-test", "stream-b")
	if err != nil {
		t.Fatalf("CreateLogStream (b): %v", err)
	}

	now := time.Now().UTC()

	eventsA := []loggingdriver.LogEvent{
		{Timestamp: now.Add(-3 * time.Minute), Message: "INFO starting"},
		{Timestamp: now.Add(-2 * time.Minute), Message: "ERROR disk full"},
		{Timestamp: now.Add(-time.Minute), Message: "INFO recovered"},
	}

	eventsB := []loggingdriver.LogEvent{
		{Timestamp: now.Add(-2 * time.Minute), Message: "ERROR timeout"},
		{Timestamp: now, Message: "INFO healthy"},
	}

	err = d.PutLogEvents(ctx, "filter-test", "stream-a", eventsA)
	if err != nil {
		t.Fatalf("PutLogEvents (a): %v", err)
	}

	err = d.PutLogEvents(ctx, "filter-test", "stream-b", eventsB)
	if err != nil {
		t.Fatalf("PutLogEvents (b): %v", err)
	}

	// Filter by pattern across all streams.
	results, err := d.FilterLogEvents(ctx, &loggingdriver.FilterLogEventsInput{
		LogGroup:      "filter-test",
		FilterPattern: "ERROR",
	})
	if err != nil {
		t.Fatalf("FilterLogEvents (ERROR): %v", err)
	}

	if len(results) != 2 {
		t.Errorf("expected 2 ERROR events, got %d", len(results))
	}

	for _, r := range results {
		if r.LogStream == "" {
			t.Error("expected non-empty LogStream on filtered event")
		}
	}

	// Filter by specific stream.
	streamResults, err := d.FilterLogEvents(
		ctx, &loggingdriver.FilterLogEventsInput{
			LogGroup:      "filter-test",
			LogStream:     "stream-a",
			FilterPattern: "ERROR",
		},
	)
	if err != nil {
		t.Fatalf("FilterLogEvents (stream-a ERROR): %v", err)
	}

	if len(streamResults) != 1 {
		t.Errorf("expected 1 event from stream-a, got %d", len(streamResults))
	}

	// Filter by time range (-2.5min to -0.5min captures 3 events).
	timeResults, err := d.FilterLogEvents(
		ctx, &loggingdriver.FilterLogEventsInput{
			LogGroup:  "filter-test",
			StartTime: now.Add(-150 * time.Second),
			EndTime:   now.Add(-30 * time.Second),
		},
	)
	if err != nil {
		t.Fatalf("FilterLogEvents (time range): %v", err)
	}

	if len(timeResults) != 3 {
		t.Errorf("expected 3 events in time range, got %d", len(timeResults))
	}

	// Filter with limit.
	limitResults, err := d.FilterLogEvents(
		ctx, &loggingdriver.FilterLogEventsInput{
			LogGroup: "filter-test",
			Limit:    2,
		},
	)
	if err != nil {
		t.Fatalf("FilterLogEvents (limit): %v", err)
	}

	if len(limitResults) > 2 {
		t.Errorf("expected at most 2 events, got %d", len(limitResults))
	}

	// Empty result for non-matching pattern.
	emptyResults, err := d.FilterLogEvents(
		ctx, &loggingdriver.FilterLogEventsInput{
			LogGroup:      "filter-test",
			FilterPattern: "CRITICAL",
		},
	)
	if err != nil {
		t.Fatalf("FilterLogEvents (no match): %v", err)
	}

	if len(emptyResults) != 0 {
		t.Errorf("expected 0 events, got %d", len(emptyResults))
	}

	// Not found log group.
	_, err = d.FilterLogEvents(ctx, &loggingdriver.FilterLogEventsInput{
		LogGroup: "nonexistent",
	})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

func TestMetricFiltersAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	d := p.CloudWatchLogs

	_, err := d.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{
		Name: "mf-test",
	})
	if err != nil {
		t.Fatalf("CreateLogGroup: %v", err)
	}

	// Put a metric filter.
	err = d.PutMetricFilter(ctx, &loggingdriver.MetricFilterConfig{
		Name:            "error-count",
		LogGroup:        "mf-test",
		FilterPattern:   "ERROR",
		MetricName:      "ErrorCount",
		MetricNamespace: "App/Errors",
		MetricValue:     "1",
	})
	if err != nil {
		t.Fatalf("PutMetricFilter: %v", err)
	}

	// Describe metric filters.
	filters, err := d.DescribeMetricFilters(ctx, "mf-test")
	if err != nil {
		t.Fatalf("DescribeMetricFilters: %v", err)
	}

	if len(filters) != 1 {
		t.Fatalf("expected 1 filter, got %d", len(filters))
	}

	f := filters[0]
	if f.Name != "error-count" {
		t.Errorf("expected name 'error-count', got %q", f.Name)
	}

	if f.FilterPattern != "ERROR" {
		t.Errorf("expected pattern 'ERROR', got %q", f.FilterPattern)
	}

	if f.MetricName != "ErrorCount" {
		t.Errorf("expected metric 'ErrorCount', got %q", f.MetricName)
	}

	if f.MetricNamespace != "App/Errors" {
		t.Errorf(
			"expected namespace 'App/Errors', got %q",
			f.MetricNamespace,
		)
	}

	if f.CreatedAt.IsZero() {
		t.Error("expected non-zero CreatedAt")
	}

	// Update existing filter by name.
	err = d.PutMetricFilter(ctx, &loggingdriver.MetricFilterConfig{
		Name:            "error-count",
		LogGroup:        "mf-test",
		FilterPattern:   "FATAL",
		MetricName:      "FatalCount",
		MetricNamespace: "App/Errors",
		MetricValue:     "1",
	})
	if err != nil {
		t.Fatalf("PutMetricFilter (update): %v", err)
	}

	filters, err = d.DescribeMetricFilters(ctx, "mf-test")
	if err != nil {
		t.Fatalf("DescribeMetricFilters after update: %v", err)
	}

	if len(filters) != 1 {
		t.Fatalf("expected 1 filter after update, got %d", len(filters))
	}

	if filters[0].FilterPattern != "FATAL" {
		t.Errorf(
			"expected updated pattern 'FATAL', got %q",
			filters[0].FilterPattern,
		)
	}

	// Delete metric filter.
	err = d.DeleteMetricFilter(ctx, "mf-test", "error-count")
	if err != nil {
		t.Fatalf("DeleteMetricFilter: %v", err)
	}

	filters, err = d.DescribeMetricFilters(ctx, "mf-test")
	if err != nil {
		t.Fatalf("DescribeMetricFilters after delete: %v", err)
	}

	if len(filters) != 0 {
		t.Errorf("expected 0 filters after delete, got %d", len(filters))
	}

	// Delete non-existent filter.
	err = d.DeleteMetricFilter(ctx, "mf-test", "nonexistent")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}

	// Describe on non-existent group.
	_, err = d.DescribeMetricFilters(ctx, "no-such-group")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}

// Integration Tests: LogQueryInput Pointer Interface
func TestLogQueryInputPointer(t *testing.T) {
	ctx := context.Background()

	providers := []struct {
		name string
		d    loggingdriver.Logging
	}{
		{"aws/cloudwatchlogs", cloudemu.NewAWS().CloudWatchLogs},
		{"azure/loganalytics", cloudemu.NewAzure().LogAnalytics},
		{"gcp/cloudlogging", cloudemu.NewGCP().CloudLogging},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// Setup: create log group and stream
			_, err := p.d.CreateLogGroup(ctx, loggingdriver.LogGroupConfig{Name: "ptr-test-group"})
			if err != nil {
				t.Fatalf("CreateLogGroup: %v", err)
			}
			_, err = p.d.CreateLogStream(ctx, "ptr-test-group", "stream-1")
			if err != nil {
				t.Fatalf("CreateLogStream: %v", err)
			}

			now := time.Now().UTC()
			events := []loggingdriver.LogEvent{
				{Timestamp: now.Add(-2 * time.Minute), Message: "info: starting up"},
				{Timestamp: now.Add(-1 * time.Minute), Message: "error: connection failed"},
				{Timestamp: now, Message: "info: recovered"},
			}
			if err := p.d.PutLogEvents(ctx, "ptr-test-group", "stream-1", events); err != nil {
				t.Fatalf("PutLogEvents: %v", err)
			}

			// Query with pointer: basic query
			results, err := p.d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
				LogGroup: "ptr-test-group",
			})
			if err != nil {
				t.Fatalf("GetLogEvents (all): %v", err)
			}
			if len(results) != 3 {
				t.Errorf("expected 3 events, got %d", len(results))
			}

			// Query with pointer: pattern filter
			filtered, err := p.d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
				LogGroup: "ptr-test-group",
				Pattern:  "error",
			})
			if err != nil {
				t.Fatalf("GetLogEvents (pattern): %v", err)
			}
			if len(filtered) != 1 {
				t.Errorf("expected 1 error event, got %d", len(filtered))
			}

			// Query with pointer: specific stream
			streamResults, err := p.d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
				LogGroup:  "ptr-test-group",
				LogStream: "stream-1",
			})
			if err != nil {
				t.Fatalf("GetLogEvents (stream): %v", err)
			}
			if len(streamResults) != 3 {
				t.Errorf("expected 3 events from stream-1, got %d", len(streamResults))
			}

			// Query with pointer: limit
			limited, err := p.d.GetLogEvents(ctx, &loggingdriver.LogQueryInput{
				LogGroup: "ptr-test-group",
				Limit:    1,
			})
			if err != nil {
				t.Fatalf("GetLogEvents (limit): %v", err)
			}
			if len(limited) != 1 {
				t.Errorf("expected 1 event with limit=1, got %d", len(limited))
			}
		})
	}
}
