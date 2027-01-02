package cloudlogging_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	logging "google.golang.org/api/logging/v2"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const testProject = "demo"

func newLoggingService(t *testing.T) *logging.Service {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-a", "p-b"))

	return newLoggingServiceFor(t, gcpserver.Drivers{CloudLogging: cloud.CloudLogging, Operations: cloud.Operations})
}

func newLoggingServiceFor(t *testing.T, drivers gcpserver.Drivers) *logging.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(drivers))
	t.Cleanup(ts.Close)

	svc, err := logging.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("logging.NewService: %v", err)
	}

	return svc
}

func TestSDKCloudLoggingWriteAndList(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	logName := "projects/" + testProject + "/logs/app-log"
	base := time.Now().UTC().Truncate(time.Millisecond)

	if _, err := svc.Entries.Write(&logging.WriteLogEntriesRequest{
		LogName: logName,
		Resource: &logging.MonitoredResource{
			Type:   "global",
			Labels: map[string]string{"project_id": testProject},
		},
		Entries: []*logging.LogEntry{
			{Timestamp: base.Format(time.RFC3339Nano), TextPayload: "hello world"},
			{Timestamp: base.Add(time.Second).Format(time.RFC3339Nano), TextPayload: "error: boom"},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Entries.Write: %v", err)
	}

	resp, err := svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + testProject},
		Filter:        `logName="` + logName + `"`,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Entries.List: %v", err)
	}

	if len(resp.Entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(resp.Entries), resp.Entries)
	}

	if resp.Entries[0].TextPayload != "hello world" {
		t.Fatalf("first entry payload = %q, want hello world", resp.Entries[0].TextPayload)
	}

	if resp.Entries[0].LogName != logName {
		t.Fatalf("first entry logName = %q, want %q", resp.Entries[0].LogName, logName)
	}
}

// TestSDKCloudLoggingStructuredFields guards the #321 fix: severity, labels and
// jsonPayload round-trip through write→list, and orderBy "timestamp desc" is
// honored.
func TestSDKCloudLoggingStructuredFields(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	logName := "projects/" + testProject + "/logs/structured"
	base := time.Now().UTC().Truncate(time.Millisecond)

	// Write OUT of timestamp order (ERROR is later but written first) so the
	// test guards a real timestamp sort, not a mere reversal of insertion order.
	if _, err := svc.Entries.Write(&logging.WriteLogEntriesRequest{
		LogName: logName,
		Entries: []*logging.LogEntry{
			{
				Timestamp:   base.Add(time.Second).Format(time.RFC3339Nano),
				Severity:    "ERROR",
				Labels:      map[string]string{"component": "api"},
				JsonPayload: googleapi.RawMessage(`{"code":500}`),
			},
			{Timestamp: base.Format(time.RFC3339Nano), TextPayload: "first", Severity: "INFO"},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Entries.Write: %v", err)
	}

	resp, err := svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + testProject},
		Filter:        `logName="` + logName + `"`,
		OrderBy:       "timestamp desc",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Entries.List: %v", err)
	}

	if len(resp.Entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(resp.Entries))
	}

	// desc order: the ERROR entry (written second) comes first.
	if resp.Entries[0].Severity != "ERROR" {
		t.Errorf("first (desc) severity = %q, want ERROR", resp.Entries[0].Severity)
	}

	if resp.Entries[0].Labels["component"] != "api" {
		t.Errorf("labels did not round-trip: %v", resp.Entries[0].Labels)
	}

	if len(resp.Entries[0].JsonPayload) == 0 {
		t.Error("jsonPayload did not round-trip")
	}
}

func TestSDKCloudLoggingLogsLifecycle(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	// A write lazily creates the log.
	if _, err := svc.Entries.Write(&logging.WriteLogEntriesRequest{
		LogName: "projects/" + testProject + "/logs/svc-log",
		Entries: []*logging.LogEntry{
			{TextPayload: "started"},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Entries.Write: %v", err)
	}

	list, err := svc.Projects.Logs.List("projects/" + testProject).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Projects.Logs.List: %v", err)
	}

	found := false
	for _, n := range list.LogNames {
		if n == "projects/"+testProject+"/logs/svc-log" {
			found = true
		}
	}

	if !found {
		t.Fatalf("Logs.List = %v, want it to contain svc-log", list.LogNames)
	}

	if _, err := svc.Projects.Logs.Delete("projects/" + testProject + "/logs/svc-log").Context(ctx).Do(); err != nil {
		t.Fatalf("Projects.Logs.Delete: %v", err)
	}

	after, err := svc.Projects.Logs.List("projects/" + testProject).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Projects.Logs.List after delete: %v", err)
	}

	for _, n := range after.LogNames {
		if n == "projects/"+testProject+"/logs/svc-log" {
			t.Fatalf("svc-log still present after delete: %v", after.LogNames)
		}
	}
}

func TestSDKCloudLoggingErrors(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	// A filter on a log that was never written matches nothing.
	resp, err := svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + testProject},
		Filter:        `logName="projects/` + testProject + `/logs/missing"`,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Entries.List(missing log): %v", err)
	}

	if len(resp.Entries) != 0 {
		t.Fatalf("Entries.List(missing log) = %d entries, want 0", len(resp.Entries))
	}

	// resourceNames is required.
	if _, err := svc.Entries.List(&logging.ListLogEntriesRequest{}).Context(ctx).Do(); err == nil {
		t.Fatal("Entries.List without resourceNames: want error, got nil")
	}
}
