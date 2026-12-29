package spanner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func mustDatabase(t *testing.T, m *Mock, instance, id string, ddl ...string) string {
	t.Helper()

	name := instName(instance) + "/databases/" + id
	if _, _, err := m.CreateDatabase(context.Background(), spdriver.CreateDatabaseConfig{
		Parent: instName(instance), Name: name, ExtraStatements: ddl,
	}); err != nil {
		t.Fatalf("CreateDatabase %s: %v", id, err)
	}

	return name
}

func TestBackupLifecycleAndRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mustInstance(t, m, "main", 1, 0)
	db := mustDatabase(t, m, "main", "orders", "CREATE TABLE t (id INT64) PRIMARY KEY(id)")
	name := instName("main") + "/backups/nightly"
	expire := m.opts.Clock.Now().Add(24 * time.Hour)

	for _, bad := range []time.Time{{}, m.opts.Clock.Now().Add(time.Hour), m.opts.Clock.Now().Add(400 * 24 * time.Hour)} {
		_, _, err := m.CreateBackup(ctx, &spdriver.CreateBackupConfig{Name: name, Database: db, ExpireTime: bad})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("expire %v: got %v, want InvalidArgument", bad, err)
		}
	}

	_, op, err := m.CreateBackup(ctx, &spdriver.CreateBackupConfig{Name: name, Database: db, ExpireTime: expire})
	if err != nil || !strings.HasPrefix(op.Name, name+"/operations/spanner-create-backup-") {
		t.Fatalf("CreateBackup: %v op=%+v", err, op)
	}

	if err := m.DeleteInstance(ctx, instName("main")); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete instance with backup: got %v, want FailedPrecondition", err)
	}

	if err := m.DropDatabase(ctx, db); err != nil {
		t.Fatalf("DropDatabase: %v", err)
	}

	restored, _, err := m.RestoreDatabase(ctx, instName("main")+"/databases/restored", name)
	if err != nil || restored.RestoreInfo == nil || restored.RestoreInfo.SourceDatabase != db || len(restored.DDL) != 1 {
		t.Fatalf("RestoreDatabase: %v %+v", err, restored)
	}

	if err := m.DeleteBackup(ctx, name); err != nil {
		t.Fatalf("DeleteBackup: %v", err)
	}

	if err := m.DeleteInstance(ctx, instName("main")); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
}

func TestDropProtection(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mustInstance(t, m, "main", 1, 0)
	db := mustDatabase(t, m, "main", "orders")
	set := func(on bool) {
		if _, _, err := m.UpdateDatabase(ctx, db, spdriver.UpdateDatabaseConfig{
			EnableDropProtection: on, FieldMask: []string{"enabledropprotection"},
		}); err != nil {
			t.Fatalf("UpdateDatabase: %v", err)
		}
	}

	set(true)

	if err := m.DropDatabase(ctx, db); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("drop protected: got %v", err)
	}

	if err := m.DeleteInstance(ctx, instName("main")); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete instance: got %v", err)
	}

	set(false)

	if err := m.DeleteInstance(ctx, instName("main")); err != nil {
		t.Fatalf("DeleteInstance: %v", err)
	}
}

func TestDatabaseOptionsAndRolesFromDDL(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mustInstance(t, m, "main", 1, 0)
	name := mustDatabase(t, m, "main", "orders", "CREATE ROLE reader", "CREATE ROLE writer")

	if _, _, err := m.UpdateDatabaseDdl(ctx, name, []string{
		"ALTER DATABASE `orders` SET OPTIONS (version_retention_period=\"3d\", default_leader = 'us-east4')",
		"DROP ROLE writer",
	}); err != nil {
		t.Fatalf("UpdateDatabaseDdl: %v", err)
	}

	db, err := m.GetDatabase(ctx, name)
	if err != nil || db.VersionRetentionPeriod != "3d" || db.DefaultLeader != "us-east4" {
		t.Fatalf("options: %v %+v", err, db)
	}

	// An out-of-range retention rejects the whole batch.
	_, _, err = m.UpdateDatabaseDdl(ctx, name, []string{
		"CREATE ROLE other", "ALTER DATABASE \"orders\" SET spanner.version_retention_period TO '30d'",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("retention: got %v", err)
	}

	roles, err := m.ListDatabaseRoles(ctx, name)
	if err != nil || len(roles) != 4 || roles[1] != "reader" {
		t.Fatalf("roles = %v (%v)", roles, err)
	}

	cfg := spdriver.UpdateDdlConfig{Statements: []string{"CREATE ROLE x"}, OperationID: "add_x"}
	if _, _, err := m.ApplyDatabaseDdl(ctx, name, cfg); err != nil {
		t.Fatalf("ApplyDatabaseDdl: %v", err)
	}

	if _, _, err := m.ApplyDatabaseDdl(ctx, name, cfg); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("repeated operation id: got %v", err)
	}
}

func TestCapacityLimits(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, c := range []struct{ nodes, units int64 }{{-1, 0}, {0, 150}, {0, 1500}, {1, 2000}, {1 << 62, 0}, {0, 50}} {
		_, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
			Name: instName("bad"), Config: cfgURL, NodeCount: c.nodes, ProcessingUnits: c.units,
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%+v: got %v, want InvalidArgument", c, err)
		}
	}

	// A masked processingUnits update ignores the stale nodeCount in the body.
	mustInstance(t, m, "main", 1, 0)

	inst, _, err := m.UpdateInstance(ctx, instName("main"), spdriver.UpdateInstanceConfig{
		NodeCount: 1, ProcessingUnits: 3000, FieldMask: []string{"processingunits"},
	})
	if err != nil || inst.NodeCount != 3 || inst.ProcessingUnits != 3000 {
		t.Fatalf("masked update: %v %+v", err, inst)
	}
}

func TestOperationsBounded(t *testing.T) {
	const maxOperations = 20

	opts := config.NewOptions(config.WithAccountID(proj))
	m := New(opts, operations.New(opts.Clock, operations.Limits{PerParent: maxOperations}))
	ctx := context.Background()

	mustInstance(t, m, "main", 1, 0)

	var last *spdriver.Operation

	for range maxOperations + 5 {
		_, op, err := m.UpdateInstance(ctx, instName("main"), spdriver.UpdateInstanceConfig{DisplayName: "Renamed"})
		if err != nil {
			t.Fatalf("UpdateInstance: %v", err)
		}

		last = op
	}

	ops, err := m.ListOperations(ctx, instName("main"))
	if err != nil || len(ops) != maxOperations || ops[0].Name != last.Name {
		t.Fatalf("ListOperations: %d ops (%v)", len(ops), err)
	}
}

func TestInstanceConfigCatalog(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg, err := m.GetInstanceConfig(ctx, "projects/p1/instanceConfigs/nam6")
	if err != nil || cfg.QuorumType != quorumMulti || len(cfg.Replicas) != 7 {
		t.Fatalf("nam6: %v %+v", err, cfg)
	}

	if _, err := m.GetInstanceConfig(ctx, "projects/p1/instanceConfigs/nope"); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown: %v", err)
	}

	all, err := m.ListInstanceConfigs(ctx, "p1")
	if err != nil || len(all) != 72 {
		t.Fatalf("catalog size = %d (%v)", len(all), err)
	}
}

func TestRestoreNeedsSameProjectAndConfig(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mustInstance(t, m, "main", 1, 0)
	db := mustDatabase(t, m, "main", "orders")
	backup := instName("main") + "/backups/nightly"

	if _, _, err := m.CreateBackup(ctx, &spdriver.CreateBackupConfig{
		Name: backup, Database: db, ExpireTime: m.opts.Clock.Now().Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	for name, config := range map[string]string{
		"projects/other/instances/main": "projects/other/instanceConfigs/regional-us-central1",
		instName("europe"):              "projects/p1/instanceConfigs/regional-europe-west1",
	} {
		if _, _, err := m.CreateInstance(ctx, spdriver.CreateInstanceConfig{
			Name: name, Config: config, DisplayName: "Target " + config[len(config)-5:], NodeCount: 1,
		}); err != nil {
			t.Fatalf("CreateInstance %s: %v", name, err)
		}

		if _, _, err := m.RestoreDatabase(ctx, name+"/databases/copy", backup); !cerrors.IsInvalidArgument(err) {
			t.Errorf("restore into %s: got %v, want InvalidArgument", name, err)
		}
	}
}

func TestCopyBackupExpiryCappedAtSource(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	clock, _ := m.opts.Clock.(*config.FakeClock)

	mustInstance(t, m, "main", 1, 0)
	db := mustDatabase(t, m, "main", "orders", "CREATE TABLE t (id INT64) PRIMARY KEY(id)")
	source := instName("main") + "/backups/source"
	limit := clock.Now().Add(maxBackupLifetime)

	_, op, err := m.CreateBackup(ctx, &spdriver.CreateBackupConfig{Name: source, Database: db, ExpireTime: limit})
	if err != nil || op.Backup.DDL != nil {
		t.Fatalf("CreateBackup: %v, operation DDL %v", err, op.Backup.DDL)
	}

	clock.Advance(48 * time.Hour)

	cfg := spdriver.CopyBackupConfig{Name: instName("main") + "/backups/copied", SourceBackup: source, ExpireTime: limit.Add(time.Hour)}
	if _, _, err := m.CopyBackup(ctx, cfg); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("copy past the source limit: got %v", err)
	}

	cfg.ExpireTime = limit

	copied, _, err := m.CopyBackup(ctx, cfg)
	if err != nil || !copied.MaxExpireTime.Equal(limit) {
		t.Fatalf("CopyBackup: %v %+v", err, copied)
	}

	if _, err := m.UpdateBackupExpireTime(ctx, cfg.Name, limit.Add(time.Hour)); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("patch past max_expire_time: got %v", err)
	}
}
