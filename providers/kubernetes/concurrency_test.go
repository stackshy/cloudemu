package kubernetes

import (
	"context"
	"fmt"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// TestConcurrentObjectWrites patches one ConfigMap from several goroutines
// while others change the objects the reads returned and save the state. The
// data plane keeps its objects behind the cluster's lock and hands out copies,
// so no write may be lost and the race detector must stay quiet.
func TestConcurrentObjectWrites(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	if _, err := api.Do(ctx, uid, configMapRequest(VerbCreate, "", `{"metadata":{"name":"race"},"data":{"seed":"1"}}`)); err != nil {
		t.Fatalf("create: %v", err)
	}

	get := func() (*corev1.ConfigMap, error) {
		res, err := api.Do(ctx, uid, configMapRequest(VerbGet, "race", ""))
		if err != nil {
			return nil, err
		}

		cm, ok := res.Object.(*corev1.ConfigMap)
		if !ok {
			return nil, fmt.Errorf("get answered %T", res.Object)
		}

		return cm, nil
	}

	const workers, iterations = 4, 25

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(2)

		go func() {
			defer wg.Done()

			for i := range iterations {
				req := configMapRequest(VerbPatch, "race", fmt.Sprintf(`{"data":{"k%d-%d":"v"}}`, w, i))
				req.PatchType = "application/merge-patch+json"

				if _, err := api.Do(ctx, uid, req); err != nil {
					t.Errorf("patch: %v", err)
					return
				}
			}
		}()

		go func() {
			defer wg.Done()

			for range iterations {
				cm, err := get()
				if err != nil {
					t.Errorf("get: %v", err)
					return
				}

				cm.Data["seed"] = "changed"

				if _, err := api.Snapshot(ctx, snapshot.Options{}); err != nil {
					t.Errorf("snapshot: %v", err)
				}
			}
		}()
	}

	wg.Wait()

	cm, err := get()
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if want := workers*iterations + 1; len(cm.Data) != want || cm.Data["seed"] != "1" {
		t.Errorf("data has %d keys and seed %q, want %d keys and seed 1", len(cm.Data), cm.Data["seed"], want)
	}
}
