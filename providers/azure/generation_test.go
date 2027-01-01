package azure_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestGenerationChangesOnEveryWrite writes to the state that Azure Cache and Log
// Analytics nest in a cache and a workspace.
// TestGuardVersionedGenerationTracksEveryChange in persist calls every method of
// every such service.
func TestGenerationChangesOnEveryWrite(t *testing.T) {
	p, ctx := azure.New(), t.Context()

	err := snapshottest.MovesOnWrites(p.Cache,
		snapshottest.Call{Name: "CreateCache", Do: func() error {
			_, err := p.Cache.CreateCache(ctx, cachedriver.CacheConfig{Name: "c"})

			return err
		}},
		snapshottest.Call{Name: "Set", Do: func() error { return p.Cache.Set(ctx, "c", "k", []byte("v"), 0) }},
		snapshottest.Call{Name: "Get", Read: true, Do: func() error {
			_, err := p.Cache.Get(ctx, "c", "k")

			return err
		}},
		snapshottest.Call{Name: "Delete", Do: func() error { return p.Cache.Delete(ctx, "c", "k") }},
	)
	if err != nil {
		t.Error(err)
	}

	events := []logdriver.LogEvent{{Timestamp: time.Now(), Message: "m"}}

	err = snapshottest.MovesOnWrites(p.LogAnalytics,
		snapshottest.Call{Name: "CreateLogGroup", Do: func() error {
			_, err := p.LogAnalytics.CreateLogGroup(ctx, logdriver.LogGroupConfig{Name: "g"})

			return err
		}},
		snapshottest.Call{Name: "CreateLogStream", Do: func() error {
			_, err := p.LogAnalytics.CreateLogStream(ctx, "g", "s")

			return err
		}},
		snapshottest.Call{Name: "PutLogEvents", Do: func() error { return p.LogAnalytics.PutLogEvents(ctx, "g", "s", events) }},
		snapshottest.Call{Name: "DeleteLogGroup", Do: func() error { return p.LogAnalytics.DeleteLogGroup(ctx, "g") }},
	)
	if err != nil {
		t.Error(err)
	}
}
