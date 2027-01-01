package kusto

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func newTestMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock))), clock
}

func ref(group, name string) driver.ClusterRef {
	return driver.ClusterRef{Subscription: "sub", ResourceGroup: group, Name: name}
}

func mustCluster(t *testing.T, m *Mock, r driver.ClusterRef, in driver.ClusterInput) *driver.Cluster {
	t.Helper()

	c, _, err := m.CreateOrUpdateCluster(context.Background(), r, in)
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster(%+v): %v", r, err)
	}

	return c
}

func assertCode(t *testing.T, what string, err error, want cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != want {
		t.Fatalf("%s: err = %v, want code %v", what, err, want)
	}
}

func TestClusterDefaultsAndTimes(t *testing.T) {
	ctx := context.Background()
	m, clock := newTestMock()
	start := clock.Now()

	c, created, err := m.CreateOrUpdateCluster(ctx, ref("rg", "adx"), driver.ClusterInput{})
	if err != nil || !created {
		t.Fatalf("create: created=%v err=%v", created, err)
	}

	if c.Location != "eastus" || c.State != driver.StateRunning || c.SKU.Name != "Standard_D11_v2" || c.SKU.Tier != "Standard" {
		t.Errorf("defaults = %+v", c)
	}

	if s := c.Settings; s.EngineType != "V3" || s.PublicNetworkAccess != "Enabled" || !*s.EnableAutoStop || *s.EnablePurge {
		t.Errorf("settings = %+v", s)
	}

	if c.URI != "https://adx.eastus.kusto.windows.net" || c.DataIngestionURI != "https://ingest-adx.eastus.kusto.windows.net" {
		t.Errorf("uris = %q, %q", c.URI, c.DataIngestionURI)
	}

	clock.Advance(time.Hour)

	c, created, err = m.CreateOrUpdateCluster(ctx, ref("RG", "ADX"), driver.ClusterInput{Location: "East US"})
	if err != nil || created {
		t.Fatalf("replace under another case: created=%v err=%v", created, err)
	}

	if !c.CreatedAt.Equal(start) || !c.UpdatedAt.Equal(start.Add(time.Hour)) {
		t.Errorf("times = %v, %v, want created %v and updated an hour later", c.CreatedAt, c.UpdatedAt, start)
	}
}

func TestClusterUpdateKeepsWhatIsNotGiven(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	yes := true

	mustCluster(t, m, ref("rg", "adx"), driver.ClusterInput{
		Tags: map[string]string{"a": "1"}, Zones: []string{"1"}, Settings: driver.ClusterSettings{EnablePurge: &yes},
	})

	c, err := m.UpdateCluster(ctx, ref("rg", "adx"), driver.ClusterInput{
		Tags: map[string]string{"b": "2"}, Settings: driver.ClusterSettings{EnableStreamingIngest: &yes},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(c.Tags) != 1 || c.Tags["b"] != "2" {
		t.Errorf("tags = %v, want them replaced as a whole", c.Tags)
	}

	if len(c.Zones) != 1 || !*c.Settings.EnablePurge || !*c.Settings.EnableStreamingIngest || !*c.Settings.EnableAutoStop {
		t.Errorf("cluster = %+v, want zones and settings kept", c)
	}
}

func TestClusterConflicts(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mustCluster(t, m, ref("rg1", "adx"), driver.ClusterInput{Location: "eastus"})

	_, _, err := m.CreateOrUpdateCluster(ctx, ref("rg2", "ADX"), driver.ClusterInput{Location: "East US"})
	assertCode(t, "same name in the same location", err, cerrors.AlreadyExists)

	mustCluster(t, m, ref("rg2", "adx"), driver.ClusterInput{Location: "westus"})

	_, _, err = m.CreateOrUpdateCluster(ctx, ref("rg1", "adx"), driver.ClusterInput{Location: "westus"})
	assertCode(t, "put with another location", err, cerrors.FailedPrecondition)

	_, err = m.UpdateCluster(ctx, ref("rg1", "adx"), driver.ClusterInput{Location: "westus"})
	assertCode(t, "patch with another location", err, cerrors.FailedPrecondition)
}

func TestClusterStartStopListDelete(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	mustCluster(t, m, ref("rg1", "b"), driver.ClusterInput{})
	mustCluster(t, m, ref("rg1", "a"), driver.ClusterInput{})
	mustCluster(t, m, ref("rg2", "c"), driver.ClusterInput{})

	if err := m.StopCluster(ctx, ref("rg1", "a")); err != nil {
		t.Fatal(err)
	}

	if c, err := m.GetCluster(ctx, ref("rg1", "a")); err != nil || c.State != driver.StateStopped {
		t.Fatalf("after stop = %+v, %v", c, err)
	}

	if err := m.StartCluster(ctx, ref("rg1", "a")); err != nil {
		t.Fatal(err)
	}

	in1, _ := m.ListClusters(ctx, "SUB", "RG1")
	all, _ := m.ListClusters(ctx, "sub", "")
	other, _ := m.ListClusters(ctx, "other", "")

	if len(in1) != 2 || in1[0].Name != "a" || in1[0].State != driver.StateRunning || len(all) != 3 || len(other) != 0 {
		t.Fatalf("lists = %+v / %d / %d", in1, len(all), len(other))
	}

	if existed, err := m.DeleteCluster(ctx, ref("rg1", "a")); !existed || err != nil {
		t.Fatalf("delete = %v, %v", existed, err)
	}

	if existed, err := m.DeleteCluster(ctx, ref("rg1", "a")); existed || err != nil {
		t.Fatalf("second delete = %v, %v", existed, err)
	}

	if err := m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "RG1"}); err != nil {
		t.Fatal(err)
	}

	if all, _ = m.ListClusters(ctx, "sub", ""); len(all) != 1 || all[0].Name != "c" {
		t.Fatalf("after purge = %+v, want only c", all)
	}
}

func TestDatabaseLifecycle(t *testing.T) {
	ctx := context.Background()
	m, clock := newTestMock()
	r := ref("rg", "adx")
	mustCluster(t, m, r, driver.ClusterInput{Location: "westus"})

	db, created, err := m.CreateOrUpdateDatabase(ctx, r, "Telemetry", driver.DatabaseInput{SoftDeletePeriod: "P30D", HotCachePeriod: "P7D"})
	if err != nil || !created || db.Location != "westus" || db.ClusterName != "adx" {
		t.Fatalf("create = %+v, created=%v, %v", db, created, err)
	}

	clock.Advance(time.Minute)

	db, err = m.UpdateDatabase(ctx, r, "telemetry", driver.DatabaseInput{HotCachePeriod: "P1D"})
	if err != nil || db.Name != "Telemetry" || db.SoftDeletePeriod != "P30D" || db.HotCachePeriod != "P1D" {
		t.Fatalf("update = %+v, %v", db, err)
	}

	db, created, err = m.CreateOrUpdateDatabase(ctx, r, "TELEMETRY", driver.DatabaseInput{})
	if err != nil || created || db.Name != "Telemetry" || db.SoftDeletePeriod != "" || !db.UpdatedAt.After(db.CreatedAt) {
		t.Fatalf("replace = %+v, created=%v, %v", db, created, err)
	}

	mustDatabase(t, m, r, "alpha")

	if dbs, err := m.ListDatabases(ctx, r); err != nil || len(dbs) != 2 || dbs[0].Name != "alpha" {
		t.Fatalf("list = %+v, %v", dbs, err)
	}

	if existed, err := m.DeleteDatabase(ctx, r, "TELEMETRY"); !existed || err != nil {
		t.Fatalf("delete = %v, %v", existed, err)
	}

	if existed, err := m.DeleteDatabase(ctx, r, "telemetry"); existed || err != nil {
		t.Fatalf("second delete = %v, %v", existed, err)
	}

	// Deleting the cluster takes its databases along.
	if _, err := m.DeleteCluster(ctx, r); err != nil {
		t.Fatal(err)
	}

	mustCluster(t, m, r, driver.ClusterInput{})

	if dbs, err := m.ListDatabases(ctx, r); err != nil || len(dbs) != 0 {
		t.Fatalf("list after the cluster was recreated = %+v, %v", dbs, err)
	}
}

func mustDatabase(t *testing.T, m *Mock, r driver.ClusterRef, name string) {
	t.Helper()

	if _, _, err := m.CreateOrUpdateDatabase(context.Background(), r, name, driver.DatabaseInput{}); err != nil {
		t.Fatalf("CreateOrUpdateDatabase(%s): %v", name, err)
	}
}

func TestMissingParentsAreNotFound(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	gone := ref("rg", "gone")

	calls := map[string]func() error{
		"get cluster":     func() error { _, err := m.GetCluster(ctx, gone); return err },
		"update cluster":  func() error { _, err := m.UpdateCluster(ctx, gone, driver.ClusterInput{}); return err },
		"start cluster":   func() error { return m.StartCluster(ctx, gone) },
		"stop cluster":    func() error { return m.StopCluster(ctx, gone) },
		"list databases":  func() error { _, err := m.ListDatabases(ctx, gone); return err },
		"get database":    func() error { _, err := m.GetDatabase(ctx, gone, "db"); return err },
		"delete database": func() error { _, err := m.DeleteDatabase(ctx, gone, "db"); return err },
		"create database": func() error {
			_, _, err := m.CreateOrUpdateDatabase(ctx, gone, "db", driver.DatabaseInput{})
			return err
		},
	}

	for name, call := range calls {
		assertCode(t, name, call(), cerrors.NotFound)
	}

	mustCluster(t, m, ref("rg", "adx"), driver.ClusterInput{})

	_, err := m.GetDatabase(ctx, ref("rg", "adx"), "db")
	assertCode(t, "get missing database", err, cerrors.NotFound)

	_, err = m.UpdateDatabase(ctx, ref("rg", "adx"), "db", driver.DatabaseInput{})
	assertCode(t, "update missing database", err, cerrors.NotFound)
}

// TestReturnedValuesAreCopies checks that a caller cannot change stored state
// through what it passed in or got back.
func TestReturnedValuesAreCopies(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	yes := true
	tags := map[string]string{"env": "dev"}
	in := driver.ClusterInput{Tags: tags, Settings: driver.ClusterSettings{EnablePurge: &yes}}
	c := mustCluster(t, m, ref("rg", "adx"), in)

	tags["env"] = "changed"
	yes = false
	c.Tags["env"] = "changed"
	*c.Settings.EnableAutoStop = false

	got, err := m.GetCluster(ctx, ref("rg", "adx"))
	if err != nil {
		t.Fatal(err)
	}

	if got.Tags["env"] != "dev" || !*got.Settings.EnablePurge || !*got.Settings.EnableAutoStop {
		t.Fatalf("stored cluster changed through a caller's value: %+v", got)
	}
}

// TestConcurrentClusterNames lets many groups race for one cluster name in
// one location: exactly one wins, and writers of its children do not lose
// each other's work.
func TestConcurrentClusterNames(t *testing.T) {
	const writers = 16

	ctx := context.Background()
	m, _ := newTestMock()
	won := make(chan driver.ClusterRef, writers)

	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			r := ref(fmt.Sprintf("rg%d", i), "adx")
			if _, created, err := m.CreateOrUpdateCluster(ctx, r, driver.ClusterInput{}); err == nil && created {
				won <- r
			}
		})
	}

	wg.Wait()
	close(won)

	if len(won) != 1 {
		t.Fatalf("%d groups created the cluster, want 1", len(won))
	}

	r := <-won
	db := driver.QueryDatabase{Cluster: "adx.eastus", Name: "db"}
	mustDatabase(t, m, r, "db")

	for i := range writers {
		wg.Go(func() {
			_, _, _ = m.CreateOrUpdateDatabase(ctx, r, fmt.Sprintf("db%d", i), driver.DatabaseInput{})
			_, _ = m.UpdateCluster(ctx, r, driver.ClusterInput{Tags: map[string]string{"i": fmt.Sprint(i)}})
			_, _ = m.RunControlCommand(ctx, db, fmt.Sprintf(".create table T%d (id:long)", i))
			_, _ = m.RunControlCommand(ctx, db, ".show database schema")
			_, _ = m.ListDatabases(ctx, r)
		})
	}

	wg.Wait()

	if dbs, err := m.ListDatabases(ctx, r); err != nil || len(dbs) != writers+1 {
		t.Fatalf("databases = %d, %v, want %d", len(dbs), err, writers+1)
	}

	if tables, err := m.RunControlCommand(ctx, db, ".show tables"); err != nil || len(tables[0].Rows) != writers {
		t.Fatalf("tables = %+v, %v, want %d", tables, err, writers)
	}
}
