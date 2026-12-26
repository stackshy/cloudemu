package serverkit

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// TestSnapshotIsOneInstant: every snapshot taken while writers change AWS, GCP
// and the Kubernetes data plane in one scope holds all three changes or none.
func TestSnapshotIsOneInstant(t *testing.T) {
	cfg := persistConfig(filepath.Join(t.TempDir(), "state.json"))
	cfg.Providers = []string{"aws", "gcp"}
	cfg.Ports = map[string]string{"aws": "0", "gcp": "0", "k8s": "0"}
	app := newTestApp(t, *cfg)

	uid, _ := app.k8s.RegisterCluster()

	ctx, cancel := context.WithCancel(t.Context())
	written := make(chan error, 1)

	go func() {
		for i := 0; ctx.Err() == nil; i++ {
			if err := writeEverywhere(app, uid, fmt.Sprintf("instant-%06d", i)); err != nil {
				written <- err

				return
			}

			time.Sleep(time.Millisecond) // the state stays small enough to freeze in time
		}

		written <- nil
	}()

	for range 50 {
		data, err := app.snapshot()
		if err != nil {
			t.Error(err)

			break
		}

		if err := sameNames(data); err != nil {
			t.Error(err)

			break
		}
	}

	cancel()

	if err := <-written; err != nil {
		t.Fatal(err)
	}
}

// writeEverywhere makes a bucket on two clouds and a config map in one scope.
func writeEverywhere(app *App, cluster, name string) error {
	ctx, exit := app.gate.EnterContext(context.Background(), "write "+name)
	defer exit()

	for _, cloud := range []string{"aws", "gcp"} {
		if err := app.backend(cloud).Seed.Storage.CreateBucket(ctx, name); err != nil {
			return err
		}
	}

	_, err := app.k8s.Do(ctx, cluster, kubernetes.Request{
		Verb: kubernetes.VerbCreate, Version: "v1", Resource: "configmaps", Namespace: "default",
		Body: fmt.Appendf(nil, `{"metadata":{"name":%q}}`, name),
	})

	return err
}

// sameNames reports an error when a part of the snapshot holds fewer or more
// of the names than another one.
func sameNames(data []byte) error {
	snap, err := persist.Decode(data)
	if err != nil {
		return err
	}

	count := map[string]int{}

	for provider, state := range snap.Providers {
		raw, err := json.Marshal(state)
		if err != nil {
			return err
		}

		seen := map[string]bool{}

		for _, part := range strings.Split(string(raw), "instant-")[1:] {
			seen[part[:6]] = true
		}

		if cloud, _, _ := strings.Cut(provider, "@"); len(seen) > 0 || count[cloud] == 0 {
			count[cloud] = len(seen)
		}
	}

	if count["aws"] != count["gcp"] || count["aws"] != count["kubernetes"] {
		return fmt.Errorf("a snapshot holds a different number of writes per cloud: %v", count)
	}

	return nil
}
