package gcp_test

import (
	"context"
	"slices"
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

	stored := func(logName string) []string {
		out, _, err := p.CloudLogging.ListEntries(ctx, &logdriver.ListEntriesRequest{
			ResourceNames: []string{"projects/demo"}, Filter: `logName="` + logName + `"`,
		})
		if err != nil {
			t.Fatal(err)
		}

		texts := []string{}
		for i := range out {
			texts = append(texts, out[i].TextPayload)
		}

		return texts
	}

	if got := stored("projects/demo/logs/app"); !slices.Equal(got, []string{"x"}) {
		t.Errorf("stored entries = %v, want [x]", got)
	}

	mixed := func(partial bool) error {
		return p.CloudLogging.WriteEntries(ctx, &logdriver.WriteEntriesRequest{
			PartialSuccess: partial,
			Entries: []logdriver.GCPLogEntry{
				{LogName: "projects/demo/logs/mixed", TextPayload: "kept"},
				{LogName: "projects/ghost/logs/app", TextPayload: "dropped"},
			},
		})
	}

	if err := mixed(false); !cerrors.IsPermissionDenied(err) || len(stored("projects/demo/logs/mixed")) != 0 {
		t.Errorf("whole batch = %v, stored %v; want PermissionDenied and none", err, stored("projects/demo/logs/mixed"))
	}

	err := mixed(true)

	detail, ok := cerrors.DetailOf[logdriver.EntryFailures](err)
	if !cerrors.IsPermissionDenied(err) || !ok || len(detail.Entries) != 1 ||
		!cerrors.IsPermissionDenied(detail.Entries[1]) {
		t.Errorf("partial write = %v, detail %v; want index 1 refused", err, detail.Entries)
	}

	if got := stored("projects/demo/logs/mixed"); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("stored after partial write = %v, want [kept]", got)
	}
}
