package containerapps_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
)

// TestConcurrentAppUpdates updates one app from several goroutines while others
// read it. A stored app is never written in place, so the race detector must stay
// quiet.
func TestConcurrentAppUpdates(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	env := mustEnv(t, m)

	input := func(tag string) *containerapps.AppInput {
		return &containerapps.AppInput{
			Location: region, EnvironmentID: env.ARMID(), Tags: map[string]string{"n": tag},
			Template: containerapps.Template{Containers: []containerapps.Container{{Name: "main", Image: "nginx"}}},
		}
	}

	if _, _, err := m.CreateOrUpdateApp(ctx, sub, rg, appNm, input("")); err != nil {
		t.Fatalf("create app: %v", err)
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				if _, _, err := m.CreateOrUpdateApp(ctx, sub, rg, appNm, input(fmt.Sprintf("%d-%d", w, i))); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				if app, err := m.GetApp(ctx, sub, rg, appNm); err == nil {
					_ = len(app.Tags["n"])
				}

				_, _ = m.ListRevisions(ctx, sub, rg, appNm)
			}
		}()
	}

	wg.Wait()

	app, err := m.GetApp(ctx, sub, rg, appNm)
	if err != nil || app.Tags["n"] == "" {
		t.Fatalf("app = %+v, %v, want the last tag", app, err)
	}
}
