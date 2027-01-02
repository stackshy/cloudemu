package sql

import (
	"context"
	"maps"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func assertTagsEqual(t *testing.T, label string, got, want map[string]string) {
	t.Helper()

	if !maps.Equal(got, want) {
		t.Fatalf("%s tags = %v, want %v", label, got, want)
	}
}

func TestElasticPoolTagsAndPatchSemantics(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	in := map[string]string{"p": "1", "keep": "yes"}

	created, err := m.CreateElasticPool(ctx, rdsdriver.ElasticPoolConfig{
		Server: "srv", Name: "p1", SKUName: "GP_Gen5", Tags: in,
	})
	if err != nil {
		t.Fatalf("CreateElasticPool: %v", err)
	}

	assertTagsEqual(t, "create", created.Tags, map[string]string{"p": "1", "keep": "yes"})

	// Mutating caller input or returned map must not corrupt stored tags.
	in["p"] = "mutated"
	created.Tags["keep"] = "mutated"

	got, err := m.GetElasticPool(ctx, "srv", "p1")
	if err != nil {
		t.Fatalf("GetElasticPool: %v", err)
	}

	assertTagsEqual(t, "get", got.Tags, map[string]string{"p": "1", "keep": "yes"})

	list, err := m.ListElasticPools(ctx, "srv")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListElasticPools: len=%d err=%v", len(list), err)
	}

	assertTagsEqual(t, "list", list[0].Tags, map[string]string{"p": "1", "keep": "yes"})

	// Nil Tags on update keeps existing tags.
	upd, err := m.UpdateElasticPool(ctx, rdsdriver.ElasticPoolConfig{
		Server: "srv", Name: "p1", MaxCapacity: 8,
	})
	if err != nil {
		t.Fatalf("UpdateElasticPool nil tags: %v", err)
	}

	assertTagsEqual(t, "update omitted", upd.Tags, map[string]string{"p": "1", "keep": "yes"})

	// Non-nil Tags replaces existing tags.
	upd, err = m.UpdateElasticPool(ctx, rdsdriver.ElasticPoolConfig{
		Server: "srv", Name: "p1", Tags: map[string]string{"p": "2"},
	})
	if err != nil {
		t.Fatalf("UpdateElasticPool replace tags: %v", err)
	}

	assertTagsEqual(t, "update replace", upd.Tags, map[string]string{"p": "2"})

	// Explicit empty map clears existing tags.
	upd, err = m.UpdateElasticPool(ctx, rdsdriver.ElasticPoolConfig{
		Server: "srv", Name: "p1", Tags: map[string]string{},
	})
	if err != nil {
		t.Fatalf("UpdateElasticPool empty tags: %v", err)
	}

	assertTagsEqual(t, "update clear", upd.Tags, map[string]string{})
}

func TestFailoverGroupTagsAndPatchSemantics(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	in := map[string]string{"f": "1", "keep": "yes"}

	created, err := m.CreateFailoverGroup(ctx, rdsdriver.FailoverGroupConfig{
		Server: "srv", Name: "fg1", FailoverPolicy: "Manual", PartnerServers: []string{"p"}, Tags: in,
	})
	if err != nil {
		t.Fatalf("CreateFailoverGroup: %v", err)
	}

	assertTagsEqual(t, "create", created.Tags, map[string]string{"f": "1", "keep": "yes"})

	in["f"] = "mutated"
	created.Tags["keep"] = "mutated"

	got, err := m.GetFailoverGroup(ctx, "srv", "fg1")
	if err != nil {
		t.Fatalf("GetFailoverGroup: %v", err)
	}

	assertTagsEqual(t, "get", got.Tags, map[string]string{"f": "1", "keep": "yes"})

	list, err := m.ListFailoverGroups(ctx, "srv")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListFailoverGroups: len=%d err=%v", len(list), err)
	}

	assertTagsEqual(t, "list", list[0].Tags, map[string]string{"f": "1", "keep": "yes"})

	// Nil Tags on update keeps existing tags.
	upd, err := m.UpdateFailoverGroup(ctx, rdsdriver.FailoverGroupConfig{
		Server: "srv", Name: "fg1", GracePeriodMinutes: 60,
	})
	if err != nil {
		t.Fatalf("UpdateFailoverGroup nil tags: %v", err)
	}

	assertTagsEqual(t, "update omitted", upd.Tags, map[string]string{"f": "1", "keep": "yes"})

	// Non-nil Tags replaces existing tags.
	upd, err = m.UpdateFailoverGroup(ctx, rdsdriver.FailoverGroupConfig{
		Server: "srv", Name: "fg1", Tags: map[string]string{"f": "2"},
	})
	if err != nil {
		t.Fatalf("UpdateFailoverGroup replace tags: %v", err)
	}

	assertTagsEqual(t, "update replace", upd.Tags, map[string]string{"f": "2"})

	// Explicit empty map clears existing tags.
	upd, err = m.UpdateFailoverGroup(ctx, rdsdriver.FailoverGroupConfig{
		Server: "srv", Name: "fg1", Tags: map[string]string{},
	})
	if err != nil {
		t.Fatalf("UpdateFailoverGroup empty tags: %v", err)
	}

	assertTagsEqual(t, "update clear", upd.Tags, map[string]string{})
}

func TestManagedDatabaseTagsAndUpdate(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	if _, err := m.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{
		Name: "mi1", SubnetID: "/subnets/mi",
	}); err != nil {
		t.Fatalf("CreateManagedInstance: %v", err)
	}

	in := map[string]string{"a": "b", "keep": "yes"}

	created, err := m.CreateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "md1", Tags: in,
	})
	if err != nil {
		t.Fatalf("CreateManagedDatabase: %v", err)
	}

	assertTagsEqual(t, "create", created.Tags, map[string]string{"a": "b", "keep": "yes"})

	in["a"] = "mutated"
	created.Tags["keep"] = "mutated"

	got, err := m.GetManagedDatabase(ctx, "mi1", "md1")
	if err != nil {
		t.Fatalf("GetManagedDatabase: %v", err)
	}

	assertTagsEqual(t, "get", got.Tags, map[string]string{"a": "b", "keep": "yes"})

	list, err := m.ListManagedDatabases(ctx, "mi1")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListManagedDatabases: len=%d err=%v", len(list), err)
	}

	assertTagsEqual(t, "list", list[0].Tags, map[string]string{"a": "b", "keep": "yes"})

	// Nil Tags on update keeps existing tags.
	upd, err := m.UpdateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "md1",
	})
	if err != nil {
		t.Fatalf("UpdateManagedDatabase nil tags: %v", err)
	}

	assertTagsEqual(t, "update omitted", upd.Tags, map[string]string{"a": "b", "keep": "yes"})

	// Non-nil Tags replaces existing tags.
	upd, err = m.UpdateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "md1", Tags: map[string]string{"c": "d"},
	})
	if err != nil {
		t.Fatalf("UpdateManagedDatabase replace tags: %v", err)
	}

	assertTagsEqual(t, "update replace", upd.Tags, map[string]string{"c": "d"})

	// Explicit empty map clears existing tags.
	upd, err = m.UpdateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "md1", Tags: map[string]string{},
	})
	if err != nil {
		t.Fatalf("UpdateManagedDatabase empty tags: %v", err)
	}

	assertTagsEqual(t, "update clear", upd.Tags, map[string]string{})

	// Updating a missing managed database returns NotFound.
	if _, err := m.UpdateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "missing", Tags: map[string]string{"x": "y"},
	}); err == nil {
		t.Fatal("UpdateManagedDatabase on missing db: expected NotFound")
	}
}

func TestSnapshotRoundTripSQLSubresourceTags(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{ID: "srv1"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := src.CreateElasticPool(ctx, rdsdriver.ElasticPoolConfig{
		Server: "srv1", Name: "p1", SKUName: "GP_Gen5", Tags: map[string]string{"p": "1"},
	}); err != nil {
		t.Fatalf("CreateElasticPool: %v", err)
	}

	if _, err := src.CreateFailoverGroup(ctx, rdsdriver.FailoverGroupConfig{
		Server: "srv1", Name: "fg1", FailoverPolicy: "Manual", Tags: map[string]string{"f": "1"},
	}); err != nil {
		t.Fatalf("CreateFailoverGroup: %v", err)
	}

	if _, err := src.CreateManagedInstance(ctx, rdsdriver.ManagedInstanceConfig{
		Name: "mi1", SubnetID: "/subnets/mi",
	}); err != nil {
		t.Fatalf("CreateManagedInstance: %v", err)
	}

	if _, err := src.CreateManagedDatabase(ctx, rdsdriver.ManagedDatabaseConfig{
		Instance: "mi1", Name: "md1", Tags: map[string]string{"m": "1"},
	}); err != nil {
		t.Fatalf("CreateManagedDatabase: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, data))

	ep, err := dst.GetElasticPool(ctx, "srv1", "p1")
	requireNoError(t, err)
	assertTagsEqual(t, "snapshot elasticPool", ep.Tags, map[string]string{"p": "1"})

	fg, err := dst.GetFailoverGroup(ctx, "srv1", "fg1")
	requireNoError(t, err)
	assertTagsEqual(t, "snapshot failoverGroup", fg.Tags, map[string]string{"f": "1"})

	md, err := dst.GetManagedDatabase(ctx, "mi1", "md1")
	requireNoError(t, err)
	assertTagsEqual(t, "snapshot managedDatabase", md.Tags, map[string]string{"m": "1"})
}
