package gcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// The status of a failure comes from the shared error writer, not the body.
func TestAuditLogRecordsHandlerError(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("p"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	do(t, ts, http.MethodDelete, "/v1/projects/p/topics/absent", "")

	entries, _, err := p.CloudLogging.ListEntries(context.Background(), &logdriver.ListEntriesRequest{
		ResourceNames: []string{"projects/p"}, Filter: `severity=ERROR`,
	})
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v", entries, err)
	}

	status, ok := entries[0].ProtoPayload["status"].(map[string]any)
	if !ok || fmt.Sprint(status["code"]) != "5" || status["message"] == "" {
		t.Fatalf("status = %v, want NOT_FOUND with a message", status)
	}
}

func TestAuditLogAdminActivityShape(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	// Auditing stays on when the logging driver runs a chaos engine.
	p := cloudemu.NewGCP(config.WithGCPProjects("p"), config.WithInterceptors(engine))

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	do(t, ts, http.MethodPost, "/v1/projects/p:setIamPolicy", `{"policy":{}}`)
	do(t, ts, http.MethodPost, "/v1/projects/p:getIamPolicy", `{}`)
	do(t, ts, http.MethodPost, "/storage/v1/b?project=p", `{"name":"audit-bkt"}`)
	do(t, ts, http.MethodPost, "/storage/v1/b?project=p", `{"name":"audit-bkt"}`)
	do(t, ts, http.MethodPost, "/upload/storage/v1/b/audit-bkt/o?uploadType=media&name=a/b.txt", `x`)
	do(t, ts, http.MethodDelete, "/storage/v1/b/audit-bkt/o/a%2Fb.txt", "")
	do(t, ts, http.MethodDelete, "/storage/v1/b/audit-bkt", "")

	entries, _, err := p.CloudLogging.ListEntries(context.Background(), &logdriver.ListEntriesRequest{
		ResourceNames: []string{"projects/p"}, Filter: `log_id("cloudaudit.googleapis.com/activity")`,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(entries))
	for i := range entries {
		got = append(got, entries[i].Severity+" "+entries[i].ProtoPayload["methodName"].(string)+
			" "+entries[i].ProtoPayload["resourceName"].(string))

		if status, ok := entries[i].ProtoPayload["status"].(map[string]any); ok && status["code"] != float64(6) && status["code"] != 6 {
			t.Errorf("status = %v, want ALREADY_EXISTS", status)
		}
	}

	want := []string{
		"NOTICE cloudresourcemanager.projects.setIamPolicy projects/p",
		"NOTICE storage.buckets.create projects/_/buckets/audit-bkt",
		"ERROR storage.buckets.create projects/_/buckets/audit-bkt",
		"NOTICE storage.buckets.delete projects/_/buckets/audit-bkt",
	}
	if len(got) != len(want) {
		t.Fatalf("audit entries = %q, want %q", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %q, want %q", i, got[i], want[i])
		}
	}
}
