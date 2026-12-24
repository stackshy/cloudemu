package chaos_test

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

func TestWrapLoggingKeepsGCPSurface(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	defer engine.Stop()

	wrapped, ok := chaos.WrapLogging(cloudemu.NewGCP().CloudLogging, engine).(logdriver.GCPLogging)
	if !ok {
		t.Fatal("wrapper dropped GCPLogging")
	}

	ctx := context.Background()
	write := &logdriver.WriteEntriesRequest{Entries: []logdriver.GCPLogEntry{{LogName: "projects/p/logs/a", TextPayload: "x"}}}
	read := &logdriver.ListEntriesRequest{ResourceNames: []string{"projects/p"}}

	if err := wrapped.WriteEntries(ctx, write); err != nil {
		t.Fatal(err)
	}

	engine.Apply(chaos.ServiceOutage("logging", time.Minute))

	if err := wrapped.WriteEntries(ctx, write); err == nil {
		t.Fatal("WriteEntries ignored chaos")
	}

	if _, _, err := wrapped.ListEntries(ctx, read); err == nil {
		t.Fatal("ListEntries ignored chaos")
	}

	if _, ok := chaos.WrapLogging(cloudemu.NewAWS().CloudWatchLogs, engine).(logdriver.GCPLogging); ok {
		t.Fatal("a non GCP backend gained GCPLogging")
	}
}
