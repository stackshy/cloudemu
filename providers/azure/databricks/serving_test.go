package databricks

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func TestServingPerWorkspace(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	one, two := workspaceIn(t, m, "one", "eastus"), workspaceIn(t, m, "two", "eastus")
	cfg := driver.ServingEndpointConfig{Name: "ep"}

	_, err := m.CreateServingEndpoint(ctx, one, cfg)
	requireNoError(t, err)

	_, err = m.CreateServingEndpoint(ctx, one, cfg)
	assertEqual(t, true, errors.IsAlreadyExists(err))

	_, err = m.GetServingEndpoint(ctx, two, "ep")
	assertEqual(t, true, errors.IsNotFound(err))
	assertEqual(t, true, errors.IsNotFound(m.DeleteServingEndpoint(ctx, two, "ep")))

	_, err = m.UpdateServingConfig(ctx, two, "ep", driver.ServingConfig{})
	assertEqual(t, true, errors.IsNotFound(err))

	list, err := m.ListServingEndpoints(ctx, two)
	requireNoError(t, err)
	assertEqual(t, 0, len(list))

	for _, name := range []string{"", "a/b"} {
		_, err = m.CreateServingEndpoint(ctx, one, driver.ServingEndpointConfig{Name: name})
		assertEqual(t, true, errors.IsInvalidArgument(err))
	}

	_, err = m.CreateServingEndpoint(ctx, two, cfg)
	requireNoError(t, err)
	requireNoError(t, m.DeleteWorkspace(ctx, validConfig().ResourceGroup, "one"))
	assertEqual(t, 1, m.serving.Len())
}

func TestServingConfigAndTags(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	ep, err := m.CreateServingEndpoint(ctx, "", driver.ServingEndpointConfig{
		Name: "ep", Tags: []driver.ServingTag{{Key: "env", Value: "v1"}, {Key: "old"}},
		Config: driver.ServingConfig{Entities: []driver.ServedEntity{{Entity: "models.churn", Version: "1", Settings: json.RawMessage(`{}`)}}},
	})
	requireNoError(t, err)
	assertEqual(t, "models_churn-1", ep.Config.Entities[0].Name)
	assertEqual(t, int64(1), ep.ConfigVersion)

	ep, err = m.UpdateServingConfig(ctx, "", "ep", driver.ServingConfig{Models: []driver.ServedEntity{{Name: "m"}}})
	requireNoError(t, err)
	assertEqual(t, 0, len(ep.Config.Entities))
	assertEqual(t, "m", ep.Config.Models[0].Name)
	assertEqual(t, int64(2), ep.ConfigVersion)

	tags, err := m.PatchServingTags(ctx, "", "ep", []driver.ServingTag{{Key: "env", Value: "v2"}, {Key: "new"}}, []string{"old"})
	requireNoError(t, err)
	assertEqual(t, 2, len(tags))
	assertEqual(t, driver.ServingTag{Key: "env", Value: "v2"}, tags[0])

	_, err = m.PatchServingTags(ctx, "", "x", nil, nil)
	assertEqual(t, true, errors.IsNotFound(err))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	got, err := restored.GetServingEndpoint(ctx, "", "ep")
	requireNoError(t, err)
	assertEqual(t, ep.ID, got.ID)
	assertEqual(t, 2, len(got.Tags))
}

// TestServingConcurrent tags one endpoint from many requests. Run with -race.
func TestServingConcurrent(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateServingEndpoint(ctx, "", driver.ServingEndpointConfig{Name: "ep"})
	requireNoError(t, err)

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			if _, err := m.PatchServingTags(ctx, "", "ep", []driver.ServingTag{{Key: fmt.Sprint(i)}}, nil); err != nil {
				t.Error(err)
			}

			if _, err := m.ListServingEndpoints(ctx, ""); err != nil {
				t.Error(err)
			}

			if _, err := m.CreatePipeline(ctx, "", driver.PipelineSpec{Name: "p"}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	ep, err := m.GetServingEndpoint(ctx, "", "ep")
	requireNoError(t, err)
	assertEqual(t, 16, len(ep.Tags))
	assertEqual(t, 16, m.pipelines.Len())
}
