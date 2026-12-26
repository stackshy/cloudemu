package cloudlogging_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	logging "google.golang.org/api/logging/v2"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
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

// TestSDKBucketAsyncOperationGet guards that the operations of createAsync and
// updateAsync can be polled, with Cloud Logging alone and next to Cloud Run
// and Cloud Functions, which share the /v2 operations path.
func TestSDKBucketAsyncOperationGet(t *testing.T) {
	cloud := cloudemu.NewGCP()

	for name, drivers := range map[string]gcpserver.Drivers{
		"alone": {CloudLogging: cloud.CloudLogging},
		"shared path": {
			CloudLogging: cloud.CloudLogging, CloudRun: cloud.CloudRun, CloudFunctions: cloud.CloudFunctions,
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc := newLoggingServiceFor(t, drivers)
			ctx := context.Background()
			location := parityParent + "/locations/us-central1"
			id := strings.ReplaceAll(name, " ", "-")

			create, err := svc.Projects.Locations.Buckets.CreateAsync(location, &logging.LogBucket{RetentionDays: 7}).
				BucketId(id).Context(ctx).Do()
			if err != nil {
				t.Fatalf("CreateAsync: %v", err)
			}

			names := map[string]bool{create.Name: true}

			for _, days := range []int64{9, 11} {
				op, err := svc.Projects.Locations.Buckets.UpdateAsync(location+"/buckets/"+id,
					&logging.LogBucket{RetentionDays: days}).UpdateMask("retentionDays").Context(ctx).Do()
				if err != nil {
					t.Fatalf("UpdateAsync: %v", err)
				}

				names[op.Name] = true

				assertBucketOperation(t, svc, op.Name, days)
			}

			// A later operation must not replace the result of an earlier one.
			assertBucketOperation(t, svc, create.Name, 7)

			if len(names) != 3 {
				t.Errorf("operation names are not unique: %v", names)
			}

			_, err = svc.Projects.Locations.Operations.Get(location + "/operations/nope").Context(ctx).Do()
			assertCode(t, "Operations.Get(unknown)", err, 404)

			org := "organizations/123/locations/global"

			op, err := svc.Organizations.Locations.Buckets.CreateAsync(org, &logging.LogBucket{RetentionDays: 5}).
				BucketId(id).Context(ctx).Do()
			if err != nil {
				t.Fatalf("Organizations CreateAsync: %v", err)
			}

			if got, err := svc.Organizations.Locations.Operations.Get(op.Name).Context(ctx).Do(); err != nil || !got.Done {
				t.Fatalf("Organizations Operations.Get = %+v, %v", got, err)
			}
		})
	}
}

func assertBucketOperation(t *testing.T, svc *logging.Service, name string, retentionDays int64) {
	t.Helper()

	op, err := svc.Projects.Locations.Operations.Get(name).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Operations.Get(%s): %v", name, err)
	}

	var bucket logging.LogBucket
	if err := json.Unmarshal(op.Response, &bucket); err != nil {
		t.Fatalf("operation response: %v", err)
	}

	if op.Name != name || !op.Done || len(op.Metadata) == 0 || bucket.RetentionDays != retentionDays {
		t.Errorf("Operations.Get(%s) = %+v, bucket %+v; want done with retentionDays %d", name, op, bucket, retentionDays)
	}
}
