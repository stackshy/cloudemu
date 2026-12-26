package cloudwatchlogs

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	if _, err := m.CreateLogGroup(ctx, driver.LogGroupConfig{Name: "g", Tags: map[string]string{"env": "before"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateLogStream(ctx, "g", "s"); err != nil {
		t.Fatal(err)
	}

	log := func(msg string) error {
		return m.PutLogEvents(ctx, "g", "s", []driver.LogEvent{{Timestamp: m.opts.Clock.Now(), Message: msg}})
	}

	if err := log("first"); err != nil {
		t.Fatal(err)
	}

	err := snapshottest.Isolated(ctx, m, func() error {
		return errors.Join(
			log("second"),
			m.PutRetentionPolicy(ctx, "g", 7),
			m.TagLogGroup(ctx, "g", map[string]string{"env": "after"}),
			m.PutMetricFilter(ctx, &driver.MetricFilterConfig{
				Name: "f", LogGroup: "g", MetricName: "n", MetricNamespace: "ns", MetricValue: "1",
			}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
