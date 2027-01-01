package cloudlogging

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestUnlockEffects has a monitoring service that lists the entries before it
// answers: a slow one holds up neither the write nor a read.
func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) {
		_, _, _ = m.ListEntries(ctx, &driver.ListEntriesRequest{ResourceNames: []string{"projects/p"}})
	}
	m.SetMonitoring(mon)

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		return m.WriteEntries(ctx, &driver.WriteEntriesRequest{
			LogName: "projects/p/logs/app", Entries: []driver.GCPLogEntry{{TextPayload: "hi"}},
		})
	})
}
