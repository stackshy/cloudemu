package gcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const auditLogName = "cloudaudit.googleapis.com/activity"

// TestAuditLogRecordsMutatingOp verifies a mutating GCP API operation is
// auto-recorded as a Cloud Audit Log entry in Cloud Logging, the GCP analogue
// of AWS CloudTrail LookupEvents reflecting a mutating call.
func TestAuditLogRecordsMutatingOp(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo", "other"))
	srv := gcpserver.New(gcpserver.DriversFrom(p))

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// PUT a Pub/Sub topic, a mutating operation the server handles.
	code, _ := do(t, ts, http.MethodPut, "/v1/projects/demo/topics/audit-topic", `{}`)
	if code < 200 || code >= 300 {
		t.Fatalf("create topic: status %d", code)
	}

	events, err := p.CloudLogging.GetLogEvents(scope.WithProject(context.Background(), "demo"), &logdriver.LogQueryInput{
		LogGroup: auditLogName,
	})
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}

	if len(events) == 0 {
		t.Fatal("expected an audit log entry for the mutating op, got none")
	}

	joined := ""
	for i := range events {
		joined += events[i].Message
	}

	if !strings.Contains(joined, "AuditLog") || !strings.Contains(joined, "topics/audit-topic") {
		t.Fatalf("audit entry missing expected fields: %s", joined)
	}
}

// TestAuditLogUsesInjectedClock verifies the audit entry timestamp comes from
// the provider's clock (a FakeClock here) rather than time.Now(), so the log is
// deterministic.
func TestAuditLogUsesInjectedClock(t *testing.T) {
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := cloudemu.NewGCP(config.WithGCPProjects("demo", "other"), config.WithClock(config.NewFakeClock(fixed)))
	srv := gcpserver.New(gcpserver.DriversFrom(p))

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	code, _ := do(t, ts, http.MethodPut, "/v1/projects/demo/topics/clock-topic", `{}`)
	if code < 200 || code >= 300 {
		t.Fatalf("create topic: status %d", code)
	}

	events, err := p.CloudLogging.GetLogEvents(scope.WithProject(context.Background(), "demo"), &logdriver.LogQueryInput{
		LogGroup: auditLogName,
	})
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}

	if len(events) == 0 {
		t.Fatal("expected an audit log entry, got none")
	}

	if !events[len(events)-1].Timestamp.Equal(fixed) {
		t.Fatalf("audit entry timestamp = %v, want the injected clock time %v",
			events[len(events)-1].Timestamp, fixed)
	}
}

// TestAuditLogSkipsReads verifies a read-only (GET) operation is not recorded:
// Admin Activity audit logs record writes/deletes/actions, not reads.
func TestAuditLogSkipsReads(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo", "other"))
	srv := gcpserver.New(gcpserver.DriversFrom(p))

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// A GET (list topics) must not produce an audit entry.
	do(t, ts, http.MethodGet, "/v1/projects/demo/topics", "")

	events, err := p.CloudLogging.GetLogEvents(context.Background(), &logdriver.LogQueryInput{
		LogGroup: auditLogName,
	})
	// The audit log group may not exist yet (no writes); a not-found is
	// equivalent to "no audit entries".
	if err == nil && len(events) != 0 {
		t.Fatalf("expected no audit entries for a read, got %d", len(events))
	}
}

// TestAuditLogEntryShape checks the entry matches a Cloud Audit Log: severity
// NOTICE, a protoPayload, a per-service name and the project's own log.
func TestAuditLogEntryShape(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo", "other"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	do(t, ts, http.MethodPut, "/v1/projects/demo/topics/shape-topic", `{}`)

	entries, _, err := p.CloudLogging.ListEntries(context.Background(), &logdriver.ListEntriesRequest{
		ResourceNames: []string{"projects/demo"},
		Filter:        `severity=NOTICE AND protoPayload.serviceName="pubsub.googleapis.com"`,
	})
	if err != nil || len(entries) != 1 {
		t.Fatalf("ListEntries = %+v, %v; want one audit entry", entries, err)
	}

	e := entries[0]
	if e.TextPayload != "" || e.InsertID == "" || e.ReceiveTimestamp.IsZero() ||
		e.ProtoPayload["methodName"] != "pubsub.topics.create" ||
		e.ProtoPayload["resourceName"] != "projects/demo/topics/shape-topic" {
		t.Fatalf("unexpected audit entry: %+v", e)
	}

	other, _, err := p.CloudLogging.ListEntries(context.Background(), &logdriver.ListEntriesRequest{
		ResourceNames: []string{"projects/other"},
	})
	if err != nil || len(other) != 0 {
		t.Fatalf("another project sees %d entries, %v", len(other), err)
	}
}
