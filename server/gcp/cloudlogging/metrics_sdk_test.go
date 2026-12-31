package cloudlogging_test

import (
	"context"
	"testing"

	logging "google.golang.org/api/logging/v2"
)

// TestSDKLogMetricsLifecycle guards create/get/list/update/delete of log-based
// metrics.
func TestSDKLogMetricsLifecycle(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	parent := "projects/" + testProject
	metricName := parent + "/metrics/error-count"

	created, err := svc.Projects.Metrics.Create(parent, &logging.LogMetric{
		Name:        "error-count",
		Description: "count of error logs",
		Filter:      `severity>=ERROR`,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.Create: %v", err)
	}

	if created.Name != "error-count" {
		t.Errorf("created metric name = %q, want error-count", created.Name)
	}

	got, err := svc.Projects.Metrics.Get(metricName).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.Get: %v", err)
	}

	if got.Filter != `severity>=ERROR` {
		t.Errorf("get filter = %q", got.Filter)
	}

	list, err := svc.Projects.Metrics.List(parent).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.List: %v", err)
	}

	if len(list.Metrics) != 1 || list.Metrics[0].Name != "error-count" {
		t.Fatalf("Metrics.List = %+v, want one error-count", list.Metrics)
	}

	updated, err := svc.Projects.Metrics.Update(metricName, &logging.LogMetric{
		Name:        "error-count",
		Description: "updated",
		Filter:      `severity>=WARNING`,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.Update: %v", err)
	}

	if updated.Filter != `severity>=WARNING` {
		t.Errorf("updated filter = %q", updated.Filter)
	}

	if _, err := svc.Projects.Metrics.Delete(metricName).Context(ctx).Do(); err != nil {
		t.Fatalf("Metrics.Delete: %v", err)
	}

	after, err := svc.Projects.Metrics.List(parent).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.List after delete: %v", err)
	}

	if len(after.Metrics) != 0 {
		t.Fatalf("metric still present after delete: %+v", after.Metrics)
	}
}

// TestSDKLogMetricUpdateCreates guards that projects.metrics.update creates a
// metric that does not exist.
func TestSDKLogMetricUpdateCreates(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()
	name := parityParent + "/metrics/upsert"

	created, err := svc.Projects.Metrics.Update(name, &logging.LogMetric{Name: "upsert", Filter: "severity>=ERROR"}).
		Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.Update(missing): %v", err)
	}

	if created.Name != "upsert" || created.CreateTime == "" || created.MetricDescriptor.MetricKind != "DELTA" {
		t.Errorf("Metrics.Update(missing) = %+v", created)
	}

	updated, err := svc.Projects.Metrics.Update(name, &logging.LogMetric{Name: "upsert", Filter: "severity>=INFO"}).
		Context(ctx).Do()
	if err != nil || updated.CreateTime != created.CreateTime {
		t.Fatalf("Metrics.Update(existing) = %+v, %v; want createTime %s", updated, err, created.CreateTime)
	}

	got, err := svc.Projects.Metrics.Get(name).Context(ctx).Do()
	if err != nil || got.Filter != "severity>=INFO" {
		t.Fatalf("Metrics.Get = %+v, %v", got, err)
	}

	_, err = svc.Projects.Metrics.Update(parityParent+"/metrics/nofilter", &logging.LogMetric{Name: "nofilter"}).
		Context(ctx).Do()
	assertCode(t, "Metrics.Update(missing, no filter)", err, 400)
}

func TestSDKLogMetricUpdateName(t *testing.T) {
	svc := newLoggingService(t)
	metrics := svc.Projects.Metrics
	name := parityParent + "/metrics/m2"
	bad := &logging.LogMetric{Name: "other", Filter: "severity>=ERROR"}

	_, err := metrics.Update(name, bad).Context(t.Context()).Do()
	assertCode(t, "Update(mismatched name)", err, 400)

	list, err := metrics.List(parityParent).Context(t.Context()).Do()
	if err != nil || len(list.Metrics) != 0 {
		t.Fatalf("List after rejected upsert = %+v, %v", list, err)
	}

	created, err := metrics.Update(name, &logging.LogMetric{Filter: "severity>=INFO"}).Context(t.Context()).Do()
	if err != nil || created.Name != "m2" {
		t.Fatalf("Update(omitted name) = %+v, %v", created, err)
	}

	_, err = metrics.Update(name, bad).Context(t.Context()).Do()
	assertCode(t, "Update(existing, mismatched name)", err, 400)

	got, err := metrics.Get(name).Context(t.Context()).Do()
	if err != nil || got.Filter != created.Filter {
		t.Fatalf("Get after rejected update = %+v, %v", got, err)
	}
}
