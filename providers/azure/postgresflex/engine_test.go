package postgresflex

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type recordingEngine struct {
	provisioned   []config.ProvisionRequest
	deprovisioned []string
	host          string
	port          int
}

func (e *recordingEngine) Provision(_ context.Context, req config.ProvisionRequest) (config.ProvisionResult, error) {
	e.provisioned = append(e.provisioned, req)

	return config.ProvisionResult{Host: e.host, Port: e.port}, nil
}

func (e *recordingEngine) Deprovision(_ context.Context, id string) error {
	e.deprovisioned = append(e.deprovisioned, id)

	return nil
}

func TestCreateServerUsesEngine(t *testing.T) {
	eng := &recordingEngine{host: "127.0.0.1", port: 55555}
	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	ctx := context.Background()

	// Azure PostgreSQL Flex sends no Engine field; the provider must still route
	// it to the real Postgres engine.
	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pgflex1", MasterUsername: "admin", MasterUserPassword: "secret", DBName: "app",
	})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	if inst.Endpoint != "127.0.0.1" || inst.Port != 55555 {
		t.Fatalf("endpoint not overridden by engine: got %s:%d", inst.Endpoint, inst.Port)
	}

	if len(eng.provisioned) != 1 || eng.provisioned[0].Username != "admin" {
		t.Fatalf("unexpected provision calls: %+v", eng.provisioned)
	}

	if err := m.DeleteInstance(ctx, "pgflex1"); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}

	if len(eng.deprovisioned) != 1 || eng.deprovisioned[0] != "pgflex1" {
		t.Fatalf("expected one deprovision for pgflex1, got %v", eng.deprovisioned)
	}
}

func TestCreateServerNoEngineIsSynthetic(t *testing.T) {
	m := New(config.NewOptions())

	inst, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{ID: "pgflex2"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	if inst.Endpoint != flexibleServerEndpoint("pgflex2") {
		t.Fatalf("without an engine the endpoint should be the synthetic FQDN, got %q", inst.Endpoint)
	}
}

type blockingEngine struct {
	enterOnce sync.Once
	entered   chan struct{}
	release   chan struct{}
}

func newBlockingEngine() *blockingEngine {
	return &blockingEngine{entered: make(chan struct{}), release: make(chan struct{})}
}

func (e *blockingEngine) Provision(_ context.Context, _ config.ProvisionRequest) (config.ProvisionResult, error) {
	e.enterOnce.Do(func() { close(e.entered) })
	<-e.release

	return config.ProvisionResult{Host: "127.0.0.1", Port: 55432}, nil
}

func (e *blockingEngine) Deprovision(_ context.Context, _ string) error { return nil }

// TestCreateInstanceReleasesLockDuringProvision proves the provider lock is
// released around the engine provision so concurrent reads never block.
func TestCreateInstanceReleasesLockDuringProvision(t *testing.T) {
	eng := newBlockingEngine()
	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	ctx := context.Background()

	created := make(chan error, 1)

	go func() {
		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pgflex1"})
		created <- err
	}()

	select {
	case <-eng.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provision never started")
	}

	describeReturned := make(chan struct{})

	go func() {
		_, _ = m.DescribeInstances(ctx, nil)
		close(describeReturned)
	}()

	select {
	case <-describeReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("DescribeInstances blocked while a provision held the provider lock")
	}

	close(eng.release)

	if err := <-created; err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	got, err := m.DescribeInstances(ctx, []string{"pgflex1"})
	if err != nil || len(got) != 1 {
		t.Fatalf("DescribeInstances: %v (%d)", err, len(got))
	}

	if got[0].Endpoint != "127.0.0.1" || got[0].Port != 55432 {
		t.Fatalf("finalized endpoint not written back: %s:%d", got[0].Endpoint, got[0].Port)
	}
}

// TestModifyServerRotatesPassword proves ModifyInstance re-runs the engine
// upsert with the new administrator password (and skips it otherwise).
func TestModifyServerRotatesPassword(t *testing.T) {
	eng := &recordingEngine{host: "127.0.0.1", port: 55432}
	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	ctx := context.Background()

	if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "pgflex1", MasterUsername: "pgadmin", MasterUserPassword: "old",
	}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	if _, err := m.ModifyInstance(ctx, "pgflex1", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new"}); err != nil {
		t.Fatalf("ModifyInstance: %v", err)
	}

	last := eng.provisioned[len(eng.provisioned)-1]
	if last.InstanceID != "pgflex1" || last.Username != "pgadmin" || last.Password != "new" {
		t.Fatalf("password rotation not sent to the engine: %+v", last)
	}

	before := len(eng.provisioned)

	if _, err := m.ModifyInstance(ctx, "pgflex1", rdsdriver.ModifyInstanceInput{InstanceClass: "Standard_B2ms"}); err != nil {
		t.Fatalf("ModifyInstance (no password): %v", err)
	}

	if len(eng.provisioned) != before {
		t.Fatalf("a modify without a password must not touch the engine, got %d extra", len(eng.provisioned)-before)
	}
}

// A replica serves the database of its source: it takes the source's address,
// also after promotion, and the engine gets no database for it. The database
// goes with the last server that uses it.
func TestReplicaUsesSourceDatabase(t *testing.T) {
	eng := &recordingEngine{host: "127.0.0.1", port: 55432}
	src := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	ctx := context.Background()

	_, err := src.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "main", SKUTier: "GeneralPurpose", MasterUsername: "adm", MasterUserPassword: "pw", DBName: "app",
	})
	requireNoError(t, err)
	addReplicas(t, src, "main", "copy", "copy2")

	// The link to the database survives a snapshot.
	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	requireNoError(t, m.Restore(ctx, data))

	check := func(when string) {
		t.Helper()

		got, err := m.DescribeInstances(ctx, []string{"copy"})
		requireNoError(t, err)

		if got[0].Endpoint != "127.0.0.1" || got[0].Port != 55432 || got[0].MasterUsername != "adm" {
			t.Errorf("%s: replica = %s@%s:%d", when, got[0].MasterUsername, got[0].Endpoint, got[0].Port)
		}

		if len(eng.provisioned) != 1 || len(eng.deprovisioned) != 0 {
			t.Errorf("%s: provisioned %+v, deprovisioned %v", when, eng.provisioned, eng.deprovisioned)
		}
	}

	check("created")
	requireNoError(t, m.StopInstance(ctx, "copy"))
	requireNoError(t, m.StartInstance(ctx, "copy"))
	requireNoError(t, m.DeleteInstance(ctx, "copy2"))
	check("other replica deleted")
	requireNoError(t, m.PromoteReplica(ctx, "copy"))
	check("promoted")
	requireNoError(t, m.DeleteInstance(ctx, "main"))
	check("old source deleted")

	_, err = m.ModifyInstance(ctx, "copy", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new"})
	requireNoError(t, err)

	last := eng.provisioned[len(eng.provisioned)-1]
	if last.InstanceID != "main" || last.DBName != "app" || last.Password != "new" {
		t.Errorf("password change after promotion went to %+v, want the shared database", last)
	}

	requireNoError(t, m.DeleteInstance(ctx, "copy"))

	if len(eng.deprovisioned) != 1 || eng.deprovisioned[0] != "main" {
		t.Errorf("deprovisioned = %v, want main", eng.deprovisioned)
	}
}

// A slow password change on the engine does not block other requests, and a
// delete waits for it.
func TestModifyReleasesLockDuringPasswordChange(t *testing.T) {
	eng := newBlockingEngine()
	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
	m.instances.Set("srv", rdsdriver.Instance{ID: "srv", Engine: "Postgres", State: rdsdriver.StateAvailable})

	ctx := context.Background()
	changed, deleted, listed := make(chan error, 1), make(chan error, 1), make(chan error, 1)

	go func() {
		_, err := m.ModifyInstance(ctx, "srv", rdsdriver.ModifyInstanceInput{MasterUserPassword: "new"})
		changed <- err
	}()

	<-eng.entered

	go func() { deleted <- m.DeleteInstance(ctx, "srv") }()
	go func() {
		_, err := m.DescribeInstances(ctx, nil)
		listed <- err
	}()

	select {
	case err := <-listed:
		requireNoError(t, err)
	case <-time.After(2 * time.Second):
		t.Error("a list waits for the password change")
	}

	select {
	case <-deleted:
		t.Fatal("the server was deleted during its password change")
	case <-time.After(100 * time.Millisecond):
	}

	close(eng.release)
	requireNoError(t, <-changed)
	requireNoError(t, <-deleted)
}

// Replicas are created and a primary is deleted at the same time: no replica
// may be left without its source.
func TestConcurrentReplicaAndDelete(t *testing.T) {
	ctx := context.Background()
	m := New(config.NewOptions(config.WithDatabaseEngine(&fixedEngine{})))

	for i := range 30 {
		source := fmt.Sprintf("main-%d", i)

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: source, SKUTier: "GeneralPurpose"})
		requireNoError(t, err)

		var wg sync.WaitGroup

		wg.Go(func() {
			_, _ = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: source + "-copy", ReadReplicaSource: source})
		})
		wg.Go(func() { _ = m.DeleteInstance(ctx, source) })
		wg.Go(func() {
			_, _ = m.ModifyInstance(ctx, source, rdsdriver.ModifyInstanceInput{MasterUserPassword: "new"})
		})
		wg.Wait()

		_, noSource := m.DescribeInstances(ctx, []string{source})
		if _, err := m.DescribeInstances(ctx, []string{source + "-copy"}); err == nil && noSource != nil {
			t.Fatalf("%s-copy is left without its source", source)
		}
	}
}

type fixedEngine struct{}

func (*fixedEngine) Provision(context.Context, config.ProvisionRequest) (config.ProvisionResult, error) {
	return config.ProvisionResult{Host: "127.0.0.1", Port: 55432}, nil
}

func (*fixedEngine) Deprovision(context.Context, string) error { return nil }

type rotatingEngine struct {
	fixedEngine
	port int
	err  error
}

func (e *rotatingEngine) Provision(context.Context, config.ProvisionRequest) (config.ProvisionResult, error) {
	return config.ProvisionResult{Host: "127.0.0.1", Port: e.port}, e.err
}

// An update that the engine refuses changes nothing.
func TestPasswordChangeFollowsEngine(t *testing.T) {
	ctx := context.Background()
	eng := &rotatingEngine{port: 55432}
	m := New(config.NewOptions(config.WithDatabaseEngine(eng)))

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv", AllocatedStorage: 32})
	requireNoError(t, err)

	input := rdsdriver.ModifyInstanceInput{MasterUserPassword: "new", AllocatedStorage: 64}
	eng.port, eng.err = 55433, errors.New("engine is down")

	if _, err := m.ModifyInstance(ctx, "srv", input); err == nil {
		t.Error("the update succeeded without its engine")
	}

	got, err := m.DescribeInstances(ctx, []string{"srv"})
	requireNoError(t, err)
	assertEqual(t, 32, got[0].AllocatedStorage)
	assertEqual(t, 55432, got[0].Port)

	eng.err = nil

	changed, err := m.ModifyInstance(ctx, "srv", input)
	requireNoError(t, err)
	assertEqual(t, 64, changed.AllocatedStorage)
}
