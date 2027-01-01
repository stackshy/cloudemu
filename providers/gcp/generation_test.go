package gcp_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// TestGenerationChangesOnEveryWrite writes to the state that Eventarc and Cloud
// Logging nest in a bus and a log. TestGuardVersionedGenerationTracksEveryChange
// in persist calls every method of every such service.
func TestGenerationChangesOnEveryWrite(t *testing.T) {
	p, ctx := gcp.New(), t.Context()

	err := snapshottest.MovesOnWrites(p.Eventarc,
		snapshottest.Call{Name: "CreateEventBus", Do: func() error {
			_, err := p.Eventarc.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "b"})

			return err
		}},
		snapshottest.Call{Name: "PutRule", Do: func() error {
			_, err := p.Eventarc.PutRule(ctx, &ebdriver.RuleConfig{Name: "r", EventBus: "b", EventPattern: `{"source":["s"]}`})

			return err
		}},
		snapshottest.Call{Name: "PutTargets", Do: func() error {
			return p.Eventarc.PutTargets(ctx, "b", "r", []ebdriver.Target{{ID: "1", ARN: "projects/p/topics/t"}})
		}},
		snapshottest.Call{Name: "ListRules", Read: true, Do: func() error {
			_, err := p.Eventarc.ListRules(ctx, "b")

			return err
		}},
		snapshottest.Call{Name: "RemoveTargets", Do: func() error { return p.Eventarc.RemoveTargets(ctx, "b", "r", []string{"1"}) }},
	)
	if err != nil {
		t.Error(err)
	}

	err = snapshottest.MovesOnWrites(p.CloudLogging,
		snapshottest.Call{Name: "CreateLogGroup", Do: func() error {
			_, err := p.CloudLogging.CreateLogGroup(ctx, logdriver.LogGroupConfig{Name: "g"})

			return err
		}},
		snapshottest.Call{Name: "CreateLogStream", Do: func() error {
			_, err := p.CloudLogging.CreateLogStream(ctx, "g", "s")

			return err
		}},
		snapshottest.Call{Name: "DeleteLogGroup", Do: func() error { return p.CloudLogging.DeleteLogGroup(ctx, "g") }},
	)
	if err != nil {
		t.Error(err)
	}
}
