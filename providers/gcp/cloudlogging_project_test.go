package gcp_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestLogEntriesNeedAProject: entries for a project that does not exist are
// refused, those of a provisioned one are stored.
func TestLogEntriesNeedAProject(t *testing.T) {
	ctx := context.Background()
	p := gcpprovider.New(config.WithGCPProjects("demo"))

	write := func(logName string) error {
		return p.CloudLogging.WriteEntries(ctx, &logdriver.WriteEntriesRequest{
			LogName: logName, Entries: []logdriver.GCPLogEntry{{TextPayload: "x"}},
		})
	}

	if err := write("projects/demo/logs/app"); err != nil {
		t.Errorf("write to a provisioned project: %v", err)
	}

	if err := write("projects/ghost/logs/app"); !cerrors.IsPermissionDenied(err) {
		t.Errorf("write to a missing project = %v, want PermissionDenied", err)
	}
}
