package vertexai

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/vertexai/driver"
)

// TestConcurrentDeploys deploys models to one endpoint from several goroutines
// while others read it. A stored value is never written in place, so the
// race detector must stay quiet and no write may be lost.
func TestConcurrentDeploys(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, ep, err := m.CreateEndpoint(ctx, driver.EndpointConfig{Location: "us-central1", DisplayName: "race"})
	if err != nil {
		t.Fatalf("create endpoint: %v", err)
	}

	_, model, err := m.UploadModel(ctx, driver.ModelConfig{Location: "us-central1", DisplayName: "race"})
	if err != nil {
		t.Fatalf("upload model: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, _, err := m.DeployModel(ctx, ep.Name, driver.DeployedModel{ID: fmt.Sprintf("%d%03d", w+1, i), Model: model.Name}); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				_, _ = m.GetEndpoint(ctx, ep.Name)
				_, _ = m.ListEndpoints(ctx, "us-central1")
			}
		}()
	}

	wg.Wait()

	got, err := m.GetEndpoint(ctx, ep.Name)
	if err != nil {
		t.Fatalf("get endpoint: %v", err)
	}

	if got := len(got.DeployedModels); got != workers*iterations {
		t.Fatalf("deployed models = %d, want %d", got, workers*iterations)
	}
}
