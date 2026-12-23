package cloudlogging_test

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/api/googleapi"
	logging "google.golang.org/api/logging/v2"
)

const parityParent = "projects/" + testProject

func assertCode(t *testing.T, what string, err error, code int) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("%s: err = %v, want HTTP %d", what, err, code)
	}
}

func TestSDKEntriesFilterAndPartialSuccess(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	req := &logging.WriteLogEntriesRequest{
		LogName: parityParent + "/logs/app",
		Entries: []*logging.LogEntry{
			{Severity: "INFO", TextPayload: "fine"},
			{Severity: "ERROR", JsonPayload: []byte(`{"code":500}`), Trace: "t1"},
			{Severity: "LOUD"},
		},
		PartialSuccess: true,
	}

	_, err := svc.Entries.Write(req).Context(ctx).Do()
	assertCode(t, "Entries.Write(partial)", err, 400)

	resp, err := svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{parityParent},
		Filter:        `severity>=ERROR AND jsonPayload.code=500`,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Entries.List: %v", err)
	}

	if len(resp.Entries) != 1 || resp.Entries[0].Trace != "t1" {
		t.Fatalf("Entries.List = %+v, want the ERROR entry", resp.Entries)
	}

	_, err = svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{parityParent}, Filter: "severity>=",
	}).Context(ctx).Do()
	assertCode(t, "Entries.List(bad filter)", err, 400)
}

func TestSDKExclusionsViewsMetrics(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()
	excl := parityParent + "/exclusions/x"

	if _, err := svc.Projects.Exclusions.Create(parityParent, &logging.LogExclusion{
		Name: "x", Filter: "severity<INFO",
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Exclusions.Create: %v", err)
	}

	got, err := svc.Projects.Exclusions.Patch(excl, &logging.LogExclusion{Disabled: true}).UpdateMask("disabled").Context(ctx).Do()
	if err != nil || !got.Disabled || got.Filter != "severity<INFO" {
		t.Fatalf("Exclusions.Patch = %+v, %v", got, err)
	}

	sink, err := svc.Projects.Sinks.Get(parityParent + "/sinks/_Default").Context(ctx).Do()
	if err != nil || len(sink.Exclusions) != 1 {
		t.Fatalf("Sinks.Get(_Default) = %+v, %v; want one exclusion", sink, err)
	}

	if _, err = svc.Projects.Exclusions.Delete(excl).Context(ctx).Do(); err != nil {
		t.Fatalf("Exclusions.Delete: %v", err)
	}

	_, err = svc.Projects.Exclusions.Get(excl).Context(ctx).Do()
	assertCode(t, "Exclusions.Get(deleted)", err, 404)

	bucket := parityParent + "/locations/global/buckets/_Default"

	view, err := svc.Projects.Locations.Buckets.Views.Create(bucket, &logging.LogView{
		Filter: `resource.type="gce_instance"`,
	}).ViewId("v1").Context(ctx).Do()
	if err != nil || view.Name != bucket+"/views/v1" {
		t.Fatalf("Views.Create = %+v, %v", view, err)
	}

	if _, err = svc.Projects.Locations.Buckets.Views.Delete(view.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("Views.Delete: %v", err)
	}

	metric, err := svc.Projects.Metrics.Create(parityParent, &logging.LogMetric{
		Name: "lat", Filter: "severity>=ERROR", ValueExtractor: "EXTRACT(jsonPayload.ms)",
		MetricDescriptor: &logging.MetricDescriptor{MetricKind: "DELTA", ValueType: "DISTRIBUTION"},
		BucketOptions: &logging.BucketOptions{ExponentialBuckets: &logging.Exponential{
			NumFiniteBuckets: 8, GrowthFactor: 2, Scale: 1,
		}},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Metrics.Create: %v", err)
	}

	if metric.BucketOptions == nil || metric.MetricDescriptor.Type != "logging.googleapis.com/user/lat" {
		t.Fatalf("Metrics.Create = %+v", metric)
	}

	descriptors, err := svc.MonitoredResourceDescriptors.List().Context(ctx).Do()
	if err != nil || len(descriptors.ResourceDescriptors) == 0 {
		t.Fatalf("MonitoredResourceDescriptors.List = %+v, %v", descriptors, err)
	}

	if _, err = svc.Organizations.Sinks.Create("organizations/123", &logging.LogSink{
		Name: "org", Destination: "storage.googleapis.com/bkt", IncludeChildren: true,
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Organizations.Sinks.Create: %v", err)
	}
}

func TestSDKBucketAsync(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()
	location := parityParent + "/locations/global"

	op, err := svc.Projects.Locations.Buckets.CreateAsync(location, &logging.LogBucket{RetentionDays: 7}).
		BucketId("async").Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("CreateAsync = %+v, %v", op, err)
	}

	op, err = svc.Projects.Locations.Buckets.UpdateAsync(location+"/buckets/async", &logging.LogBucket{RetentionDays: 9}).
		UpdateMask("retentionDays").Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("UpdateAsync = %+v, %v", op, err)
	}

	b, err := svc.Projects.Locations.Buckets.Get(location + "/buckets/async").Context(ctx).Do()
	if err != nil || b.RetentionDays != 9 {
		t.Fatalf("Get = %+v, %v; want retentionDays 9", b, err)
	}
}
