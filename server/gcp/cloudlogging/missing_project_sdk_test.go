package cloudlogging_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"google.golang.org/api/googleapi"
	logging "google.golang.org/api/logging/v2"
)

// TestSDKWriteEntriesToMissingProject: entries:write refuses a project nobody
// created and stores nothing, also for the logs of other projects in the batch.
func TestSDKWriteEntriesToMissingProject(t *testing.T) {
	svc := newLoggingService(t)
	ctx := context.Background()

	for name, req := range map[string]*logging.WriteLogEntriesRequest{
		"request log name": {
			LogName: "projects/nobody-made-this/logs/app", Entries: []*logging.LogEntry{{TextPayload: "a"}},
		},
		"entry log name": {Entries: []*logging.LogEntry{
			{LogName: "projects/" + testProject + "/logs/mixed", TextPayload: "a"},
			{LogName: "projects/nobody-made-this/logs/app", TextPayload: "b"},
		}},
	} {
		_, err := svc.Entries.Write(req).Context(ctx).Do()

		var apiErr *googleapi.Error
		if !errors.As(err, &apiErr) || apiErr.Code != http.StatusForbidden {
			t.Errorf("%s: write = %v, want 403", name, err)
		}
	}

	out, err := svc.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + testProject}, Filter: `logName="projects/` + testProject + `/logs/mixed"`,
	}).Context(ctx).Do()
	if err != nil || len(out.Entries) != 0 {
		t.Errorf("entries after a refused batch = %v, %v; want none", out.Entries, err)
	}

	if _, err := svc.Entries.Write(&logging.WriteLogEntriesRequest{
		LogName: "organizations/123/logs/app", Entries: []*logging.LogEntry{{TextPayload: "org"}},
	}).Context(ctx).Do(); err != nil {
		t.Errorf("write to an organization log: %v", err)
	}
}
