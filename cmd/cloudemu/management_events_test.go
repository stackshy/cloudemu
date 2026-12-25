//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	logging "google.golang.org/api/logging/v2"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeManagementEvents holds the audit rows: each cloud's management
// event history records calls, failed ones with their error.
func TestServeManagementEvents(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "gcp/audit/status", Run: gcpAuditStatus},
	})
}

// gcpAuditStatus is G52: a failed Pub/Sub CreateTopic (the topic exists) is
// an ERROR entry in the Cloud Audit Logs Admin Activity log, with the
// google.rpc status of the failure (ALREADY_EXISTS, code 6).
func gcpAuditStatus(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ps, err := pubsub.NewService(ctx, gcpOpts(inst, "")...)
	if err != nil {
		return err
	}

	topic := "projects/" + defaultProject + "/topics/g52-topic"

	if _, err := ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("create topic: %w", err)
	}

	_, err = ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do()
	if err := wantAPIError("create the topic again", err, http.StatusConflict, ""); err != nil {
		return err
	}

	lg, err := logging.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], nil, "")...)
	if err != nil {
		return err
	}

	list, err := lg.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + defaultProject},
		Filter:        `logName="projects/` + defaultProject + `/logs/cloudaudit.googleapis.com%2Factivity" AND severity=ERROR`,
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list audit entries: %w", err)
	}

	for _, e := range list.Entries {
		var p struct {
			ServiceName string `json:"serviceName"`
			Status      struct {
				Code int `json:"code"`
			} `json:"status"`
		}

		if err := json.Unmarshal(e.ProtoPayload, &p); err != nil {
			return err
		}

		if p.ServiceName == "pubsub.googleapis.com" && p.Status.Code == codeAlreadyExists {
			return nil
		}
	}

	return fmt.Errorf("%w: no ERROR audit entry with status ALREADY_EXISTS for the failed CreateTopic among %d entries",
		errUnexpected, len(list.Entries))
}

// codeAlreadyExists is google.rpc.Code ALREADY_EXISTS.
const codeAlreadyExists = 6
