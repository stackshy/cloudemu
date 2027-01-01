package serverkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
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

	const (
		snapshots = 30
		writes    = 50 // while each snapshot is taken
	)

	for i := range snapshots {
		written := make(chan error, 1)

		go func() {
			for w := range writes {
				if err := writeEverywhere(app, uid, fmt.Sprintf("instant-%06d", i*writes+w)); err != nil {
					written <- err

					return
				}
			}

			written <- nil
		}()

		data, err := bundleOf(app)
		if err == nil {
			err = sameNames(data)
		}

		if err := errors.Join(err, <-written); err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
}

// TestNothingChangesWhilePaused: while the writers are paused, a Step
// Functions run whose task times out changes nothing; it goes on afterwards.
func TestNothingChangesWhilePaused(t *testing.T) {
	app := newTestApp(t, *persistConfig(filepath.Join(t.TempDir(), "state.json")))
	h := app.handlerFor(app.backends["aws"], app.seedFor("aws"))

	call := func(op, body string) (out struct{ ActivityArn, StateMachineArn, ExecutionArn, Status string }) {
		t.Helper()

		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-amz-json-1.0")
		r.Header.Set("X-Amz-Target", "AWSStepFunctions."+op)

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s (%v)", op, w.Code, w.Body, err)
		}

		return out
	}
	state := func() string {
		t.Helper()

		targets, err := app.persistTargets()
		if err != nil {
			t.Fatal(err)
		}

		b, err := persisttest.Export(t.Context(), targets, persist.Options{IncludeBodies: true})
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	act := call("CreateActivity", `{"name":"slow"}`).ActivityArn
	def := fmt.Sprintf(`{"StartAt":"W","States":{"W":{"Type":"Task","Resource":%q,"TimeoutSeconds":1,"End":true}}}`, act)
	sm := call("CreateStateMachine", fmt.Sprintf(`{"name":"sm","roleArn":"arn:aws:iam::123456789012:role/r","definition":%q}`, def))
	exec := call("StartExecution", fmt.Sprintf(`{"stateMachineArn":%q}`, sm.StateMachineArn)).ExecutionArn

	resume, err := app.gate.Pause(t.Context(), captureDrain)
	if err != nil {
		t.Fatal(err)
	}

	before := state()

	time.Sleep(1500 * time.Millisecond) // the task times out meanwhile

	if state() != before {
		t.Error("the state changed while the writers were paused")
	}

	resume()

	status := ""
	for range 100 {
		if status = call("DescribeExecution", fmt.Sprintf(`{"executionArn":%q}`, exec)).Status; status == "FAILED" || status == "TIMED_OUT" {
			return
		}

		time.Sleep(20 * time.Millisecond)
	}

	t.Errorf("the execution is %s after the pause, want its timeout recorded", status)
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
	snap, err := persist.ReadBundle(bytes.NewReader(data))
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
