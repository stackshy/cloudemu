package cloudsql

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// instance gets a database with the root password it has now.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "POSTGRES_15", MasterUsername: "u", MasterUserPassword: "p",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{MasterUserPassword: "p2"}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ProvisionRequest{InstanceID: "db", Engine: "POSTGRES_15", Username: "u", Password: "p2"})

	if got, _ := to.instances.Get(to.key(ctx, "db")); got.Endpoint != again.Host {
		t.Errorf("endpoint = %q, want %q", got.Endpoint, again.Host)
	}
}

// TestReconcileSameNameInTwoProjects verifies that after restoring two projects
// sharing an instance name, ReconcileEngines registers each under its own
// engine id and deleting one leaves the other intact.
func TestReconcileSameNameInTwoProjects(t *testing.T) {
	ctx := t.Context()
	ctxA := scope.WithProject(ctx, "p1")
	ctxB := scope.WithProject(ctx, "p2")

	made := &recordingEngine{host: "127.0.0.1", port: 5432}
	from := New(config.NewOptions(config.WithDatabaseEngine(made), testClock()))

	for _, pctx := range []struct {
		ctx  context.Context
		pass string
	}{{ctxA, "pw1"}, {ctxB, "pw2"}} {
		if _, err := from.CreateInstance(pctx.ctx, rdsdriver.InstanceConfig{
			ID: "orders", Engine: "POSTGRES_15", MasterUsername: "u", MasterUserPassword: pctx.pass,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if len(made.provisioned) != 2 {
		t.Fatalf("provisioned = %+v, want 2", made.provisioned)
	}

	first, second := made.provisioned[0], made.provisioned[1]
	if first.InstanceID == second.InstanceID {
		t.Fatalf("source instances collided: %+v and %+v", first, second)
	}

	data, err := snapshottest.Take(ctx, from, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	again := &recordingEngine{host: "127.0.0.2", port: 5432}
	to := New(config.NewOptions(config.WithDatabaseEngine(again), testClock()))

	if err := to.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	if err := to.ReconcileEngines(ctx); err != nil {
		t.Fatal(err)
	}

	if len(again.provisioned) != 2 {
		t.Fatalf("reconciled = %+v, want 2", again.provisioned)
	}

	if again.provisioned[0].InstanceID == again.provisioned[1].InstanceID {
		t.Fatalf("reconciled instances collided on one engine id: %+v", again.provisioned)
	}

	if err := to.DeleteInstance(ctxA, "orders"); err != nil {
		t.Fatal(err)
	}

	if len(again.deprovisioned) != 1 || again.deprovisioned[0] != first.InstanceID {
		t.Fatalf("deprovisioned = %v, want only %q", again.deprovisioned, first.InstanceID)
	}
}

// TestReconcileSeparatesNamesSavedWithoutEngine: a state saved without an
// engine has no databases assigned, and two projects must not get one.
func TestReconcileSeparatesNamesSavedWithoutEngine(t *testing.T) {
	ctx := t.Context()
	from := New(config.NewOptions(testClock()))

	for _, project := range []string{"p1", "p2"} {
		_, err := from.CreateInstance(scope.WithProject(ctx, project),
			rdsdriver.InstanceConfig{ID: "orders", Engine: "POSTGRES_15"})
		requireNoError(t, err)
	}

	data, err := snapshottest.Take(ctx, from, snapshot.Options{})
	requireNoError(t, err)

	eng := &recordingEngine{host: "127.0.0.2", port: 5432}
	to := New(config.NewOptions(config.WithDatabaseEngine(eng), testClock()))
	requireNoError(t, to.Restore(ctx, data))
	requireNoError(t, to.ReconcileEngines(ctx))

	want := qualifiedDatabase("p2", "orders")
	if len(eng.provisioned) != 2 || eng.provisioned[0].InstanceID != "orders" ||
		eng.provisioned[1].InstanceID != want || eng.provisioned[1].DBName != want {
		t.Fatalf("provisioned = %+v, want orders and %s", eng.provisioned, want)
	}
}
