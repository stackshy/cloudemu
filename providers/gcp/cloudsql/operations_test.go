package cloudsql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestCloudSQLOperationDetail: every change leaves one operation in the
// request's project, with the type, target and detail a poll reports.
func TestCloudSQLOperationDetail(t *testing.T) {
	opts := config.NewOptions()
	ops := operations.New(opts.Clock, operations.Limits{})
	api := NewAPI(New(opts), intercept.New(opts, "gcp", intercept.WithOperations(ops)), "cloudsql")
	ctx := scope.WithProject(t.Context(), "p1")

	var backup, cert string

	create := func(id, master string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := api.CreateInstance(ctx, rdsdriver.InstanceConfig{
				ID: id, Engine: "POSTGRES_15", MasterInstanceName: master, MultiAZ: master == "",
			})

			return err
		}
	}

	for _, tc := range []struct {
		opType   string
		instance string
		child    string // the target below the instance
		call     func(ctx context.Context) error
	}{
		{opType: "CREATE", instance: "db1", call: create("db1", "")},
		{opType: "UPDATE", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{Tags: map[string]string{"a": "b"}})
			return err
		}},
		{opType: "UPDATE", instance: "db1", call: func(ctx context.Context) error { return api.StopInstance(ctx, "db1") }},
		{opType: "UPDATE", instance: "db1", call: func(ctx context.Context) error { return api.StartInstance(ctx, "db1") }},
		{opType: "RESTART", instance: "db1", call: func(ctx context.Context) error { return api.RebootInstance(ctx, "db1") }},
		{opType: "BACKUP_VOLUME", instance: "db1", child: "backup", call: func(ctx context.Context) error {
			s, err := api.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{InstanceID: "db1"})
			if err == nil {
				backup = s.ID
			}

			return err
		}},
		{opType: "RESTORE_VOLUME", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.RestoreBackup(ctx, "db1", backup)
			return err
		}},
		{opType: "CREATE", instance: "db2", call: func(ctx context.Context) error {
			_, err := api.RestoreInstanceFromSnapshot(ctx, rdsdriver.RestoreInstanceInput{NewInstanceID: "db2", SnapshotID: backup})
			return err
		}},
		{opType: "DELETE", instance: "db1", child: "backup", call: func(ctx context.Context) error {
			return api.DeleteBackupRun(ctx, "db1", backup)
		}},
		{opType: "CREATE_DATABASE", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "db1", Name: "app"})
			return err
		}},
		{opType: "UPDATE_DATABASE", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.UpdateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "db1", Name: "app", Charset: "UTF8"})
			return err
		}},
		{opType: "DELETE_DATABASE", instance: "db1", call: func(ctx context.Context) error { return api.DeleteDatabase(ctx, "db1", "app") }},
		{opType: "CREATE_USER", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.CreateUser(ctx, rdsdriver.UserConfig{Instance: "db1", Name: "u"})
			return err
		}},
		{opType: "UPDATE_USER", instance: "db1", call: func(ctx context.Context) error {
			_, err := api.UpdateUser(ctx, rdsdriver.UserConfig{Instance: "db1", Name: "u", Password: "x"})
			return err
		}},
		{opType: "DELETE_USER", instance: "db1", call: func(ctx context.Context) error { return api.DeleteUser(ctx, "db1", "u") }},
		{opType: "CREATE_SSL_CERT", instance: "db1", call: func(ctx context.Context) error {
			c, err := api.CreateSslCert(ctx, rdsdriver.SslCertConfig{Instance: "db1", CommonName: "c"})
			if err == nil {
				cert = c.Sha1Fingerprint
			}

			return err
		}},
		{opType: "DELETE_SSL_CERT", instance: "db1", call: func(ctx context.Context) error { return api.DeleteSslCert(ctx, "db1", cert) }},
		{opType: "CLONE", instance: "db3", call: func(ctx context.Context) error {
			_, err := api.CloneInstance(ctx, "db1", "db3")
			return err
		}},
		{opType: "FAILOVER", instance: "db1", call: func(ctx context.Context) error { return api.FailoverInstance(ctx, "db1") }},
		{opType: "CREATE", instance: "rep", call: create("rep", "db1")},
		{opType: "STOP_REPLICA", instance: "rep", call: func(ctx context.Context) error { return api.StopReplica(ctx, "rep") }},
		{opType: "START_REPLICA", instance: "rep", call: func(ctx context.Context) error { return api.StartReplica(ctx, "rep") }},
		{opType: "PROMOTE_REPLICA", instance: "rep", call: func(ctx context.Context) error { return api.PromoteReplica(ctx, "rep") }},
		{opType: "DELETE", instance: "db3", call: func(ctx context.Context) error { return api.DeleteInstance(ctx, "db3") }},
	} {
		slotCtx := opdriver.WithSlot(ctx)
		requireNoError(t, tc.call(slotCtx))

		op, ok := opdriver.SlotFrom(slotCtx).Operation()
		if !ok {
			t.Fatalf("%s %s left no operation", tc.opType, tc.instance)
		}

		target, id := "projects/p1/instances/"+tc.instance, tc.instance
		if tc.child != "" {
			target, id = target+"/backupRuns/"+backup, backup
		}

		var detail rdsdriver.OperationDetail
		requireNoError(t, json.Unmarshal(op.Detail, &detail))

		assertEqual(t, tc.opType, op.Type)
		assertEqual(t, target, op.Target)
		assertEqual(t, id, op.TargetID)
		assertEqual(t, "projects/p1", op.Parent)
		assertEqual(t, rdsdriver.CloudSQLOperationService, op.Service)
		assertEqual(t, opdriver.KindSQLAdmin, op.Kind)
		assertEqual(t, tc.instance, detail.Instance)
		assertEqual(t, tc.child != "" || tc.opType == "RESTORE_VOLUME", detail.BackupRunID == backup && backup != "")

		if !strings.HasPrefix(op.Name, "projects/p1/operations/operation-") {
			t.Errorf("name = %q", op.Name)
		}
	}
}

// TestReplicaReplicationNeedsReplica: replication starts and stops only on a
// read replica.
func TestReplicaReplicationNeedsReplica(t *testing.T) {
	m := newTestMock()

	_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: "primary", Engine: "MYSQL_8_0"})
	requireNoError(t, err)

	for _, id := range []string{"primary", "absent"} {
		assertError(t, m.StartReplica(t.Context(), id), true)
		assertError(t, m.StopReplica(t.Context(), id), true)
	}
}

// TestDeleteBackupRunOfInstance: a run is deleted only through its own
// instance.
func TestDeleteBackupRunOfInstance(t *testing.T) {
	m := newTestMock()

	for _, id := range []string{"db1", "db2"} {
		_, err := m.CreateInstance(t.Context(), rdsdriver.InstanceConfig{ID: id, Engine: "MYSQL_8_0"})
		requireNoError(t, err)
	}

	run, err := m.CreateSnapshot(t.Context(), rdsdriver.SnapshotConfig{InstanceID: "db1"})
	requireNoError(t, err)

	assertError(t, m.DeleteBackupRun(t.Context(), "db2", run.ID), true)
	requireNoError(t, m.DeleteBackupRun(t.Context(), "db1", run.ID))
	assertError(t, m.DeleteBackupRun(t.Context(), "db1", run.ID), true)
}
