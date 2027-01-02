package cloudsql

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestEngineCallDoesNotHoldServiceLock stops each operation in the middle of
// its engine call and reads the service meanwhile: a real engine can take
// seconds, and other clients must not wait for it.
func TestEngineCallDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name, call string
		op         func(m *Mock) error
	}{
		{"restore from snapshot", "database.Provision", func(m *Mock) error {
			_, err := m.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "new", SnapshotID: "snap"})

			return err
		}},
		{"clone", "database.Provision", func(m *Mock) error {
			_, err := m.CloneInstance(ctx, "db", "new")

			return err
		}},
		{"rotate password", "database.Provision", func(m *Mock) error {
			_, err := m.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new-secret"})

			return err
		}},
		{"delete", "database.Deprovision", func(m *Mock) error {
			return m.DeleteInstance(ctx, "db")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &enginetest.Recorder{}
			m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

			if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
				ID: "db", Engine: "POSTGRES_15", MasterUsername: "postgres", MasterUserPassword: "secret",
			}); err != nil {
				t.Fatal(err)
			}

			if _, err := m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "db"}); err != nil {
				t.Fatal(err)
			}

			rec.During(t, tc.call, func() error { return tc.op(m) }, func() error {
				_, err := m.DescribeInstances(ctx, nil)

				return err
			})
		})
	}
}

// TestDeleteDespiteEngineFailure: a delete is accepted before the server is
// gone, so an engine that cannot stop it fails no delete.
func TestDeleteDespiteEngineFailure(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	m := New(config.NewOptions(config.WithDatabaseEngine(rec.Database())))

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "POSTGRES_15", MasterUsername: "postgres", MasterUserPassword: "secret",
	}); err != nil {
		t.Fatal(err)
	}

	servetest.Expect(t, nil, "delete despite an engine failure", func() error {
		return rec.DeleteDespiteFailure(t, func() error { return m.DeleteInstance(ctx, "db") }, func() bool {
			_, err := m.DescribeInstances(ctx, []string{"db"})

			return err == nil
		})
	})
}

// gateEngine blocks the first call of each name in hold until its channel is
// closed, and fails every Deprovision with failDrop.
type gateEngine struct {
	mu       sync.Mutex
	calls    []string
	hold     map[string]chan struct{}
	entered  chan struct{}
	failDrop error
}

func (e *gateEngine) record(call string) {
	e.mu.Lock()
	e.calls = append(e.calls, call)
	gate := e.hold[call]
	delete(e.hold, call)
	e.mu.Unlock()

	if gate != nil {
		e.entered <- struct{}{}
		<-gate
	}
}

func (e *gateEngine) Provision(_ context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	e.record("create " + req.InstanceID)

	return config.ProvisionResult{Host: "127.0.0.1", Port: 5432}, nil
}

func (e *gateEngine) Deprovision(_ context.Context, id string) error {
	e.record("drop " + id)

	return e.failDrop
}

// TestSameNameWaitsForEngineCall: while one project provisions or drops the
// database of a name, a create of that name in another project waits, and then
// never gets a database that is still in use.
func TestSameNameWaitsForEngineCall(t *testing.T) {
	ctxA := scope.WithProject(context.Background(), "proj-a")
	ctxB := scope.WithProject(context.Background(), "proj-b")
	pg := rdsdriver.InstanceConfig{Engine: "POSTGRES_15", MasterUsername: "u", MasterUserPassword: "p"}
	own := "new_"

	for _, tc := range []struct {
		name, held, want string
		op               func(m *Mock) error
	}{
		{"clone", "create new", own, func(m *Mock) error {
			_, err := m.CloneInstance(ctxA, "src", "new")

			return err
		}},
		{"restore from snapshot", "create new", own, func(m *Mock) error {
			_, err := m.RestoreInstanceFromSnapshot(ctxA,
				rdsdriver.RestoreInstanceInput{NewInstanceID: "new", SnapshotID: "snap"})

			return err
		}},
		{"delete", "drop src", "src", func(m *Mock) error {
			return m.DeleteInstance(ctxA, "src")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := &gateEngine{hold: map[string]chan struct{}{}, entered: make(chan struct{})}
			m := New(config.NewOptions(config.WithDatabaseEngine(eng), testClock()))

			cfg := pg
			cfg.ID = "src"
			_, err := m.CreateInstance(ctxA, cfg)
			requireNoError(t, err)

			_, err = m.CreateSnapshot(ctxA, rdsdriver.SnapshotConfig{ID: "snap", InstanceID: "src"})
			requireNoError(t, err)

			gate := make(chan struct{})
			eng.hold[tc.held] = gate

			first, second := make(chan error, 1), make(chan error, 1)

			go func() { first <- tc.op(m) }()

			<-eng.entered

			cfg.ID = strings.Fields(tc.held)[1]

			go func() {
				_, err := m.CreateInstance(ctxB, cfg)
				second <- err
			}()

			select {
			case err := <-second:
				close(gate)
				t.Fatalf("create did not wait for %q: %v", tc.held, err)
			case <-time.After(100 * time.Millisecond):
			}

			close(gate)
			requireNoError(t, <-first)
			requireNoError(t, <-second)

			if last := eng.calls[len(eng.calls)-1]; !strings.HasPrefix(last, "create "+tc.want) {
				t.Fatalf("calls = %v, want the last to create %q", eng.calls, tc.want)
			}
		})
	}
}

// TestFailedDropKeepsTheName: a database the engine could not drop is not
// handed to another project, also after a save and restore.
func TestFailedDropKeepsTheName(t *testing.T) {
	ctxA := scope.WithProject(context.Background(), "proj-a")
	ctxB := scope.WithProject(context.Background(), "proj-b")
	eng := &gateEngine{failDrop: errors.New("engine is down")}
	m := New(config.NewOptions(config.WithDatabaseEngine(eng), testClock()))
	cfg := rdsdriver.InstanceConfig{ID: "db", Engine: "POSTGRES_15"}

	_, err := m.CreateInstance(ctxA, cfg)
	requireNoError(t, err)
	requireNoError(t, m.DeleteInstance(ctxA, "db"))

	data, err := snapshottest.Take(ctxA, m, snapshot.Options{})
	requireNoError(t, err)

	m = New(config.NewOptions(config.WithDatabaseEngine(eng), testClock()))
	requireNoError(t, m.Restore(ctxA, data))

	_, err = m.CreateInstance(ctxB, cfg)
	requireNoError(t, err)

	if last := eng.calls[len(eng.calls)-1]; last == "create db" {
		t.Fatalf("calls = %v: proj-b opened the database proj-a left", eng.calls)
	}
}
