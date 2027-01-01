package loganalytics

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestUnlockEffects has a monitoring service that writes to the same log group
// before it answers: a slow one holds up nobody else.
func TestUnlockEffects(t *testing.T) {
	m := newTestMock()
	mon := &lifecycletest.Monitoring{}
	mon.Back = func(ctx context.Context) { _, _ = m.CreateLogStream(ctx, "g", "other") }
	m.SetMonitoring(mon)

	ctx := context.Background()
	_, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "g"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.CreateLogStream(ctx, "g", "s")
	if err != nil {
		t.Fatal(err)
	}

	lifecycletest.Deferred(t, &mon.Reentrant, func(ctx context.Context) error {
		return m.PutLogEvents(ctx, "g", "s", []driver.LogEvent{{Timestamp: time.Now(), Message: "hi"}})
	})
}
