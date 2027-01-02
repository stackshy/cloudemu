package cloudsql_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	sqladmin "google.golang.org/api/sqladmin/v1"

	"github.com/stackshy/cloudemu/v2/config"
)

// TestSDKCloudSQLProjectIsolation pins that instances, their children and their
// operations belong to one project: another project neither sees nor changes
// them, and may use the same names.
func TestSDKCloudSQLProjectIsolation(t *testing.T) {
	svc, _ := newSDKClient(t)
	ctx := context.Background()

	op, err := svc.Instances.Insert("proj-a", &sqladmin.DatabaseInstance{
		Name: "iso", DatabaseVersion: "POSTGRES_16", Region: "us-central1",
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Insert in proj-a: %v", err)
	}

	if _, err := svc.Databases.Insert("proj-a", "iso", &sqladmin.Database{Name: "app"}).Context(ctx).Do(); err != nil {
		t.Fatalf("Databases.Insert in proj-a: %v", err)
	}

	_, err = svc.Instances.Get("proj-b", "iso").Context(ctx).Do()
	wantAPIError(t, "Get via proj-b", err, http.StatusNotFound, "instanceDoesNotExist")

	_, err = svc.Operations.Get("proj-b", op.Name).Context(ctx).Do()
	wantAPIError(t, "Operations.Get via proj-b", err, http.StatusNotFound, "notFound")

	_, err = svc.Databases.Get("proj-b", "iso", "app").Context(ctx).Do()
	wantAPIError(t, "Databases.Get via proj-b", err, http.StatusNotFound, "notFound")

	_, err = svc.Instances.Patch("proj-b", "iso", &sqladmin.DatabaseInstance{}).Context(ctx).Do()
	wantAPIError(t, "Patch via proj-b", err, http.StatusNotFound, "instanceDoesNotExist")

	_, err = svc.Instances.Delete("proj-b", "iso").Context(ctx).Do()
	wantAPIError(t, "Delete via proj-b", err, http.StatusNotFound, "instanceDoesNotExist")

	list, err := svc.Instances.List("proj-b").Context(ctx).Do()
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("List proj-b = %+v, %v, want no instances", list, err)
	}

	if _, err := svc.Operations.Get("proj-a", op.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("Operations.Get via proj-a: %v", err)
	}

	insertInstance(t, svc, "proj-b", "iso")

	dbs, err := svc.Databases.List("proj-b", "iso").Context(ctx).Do()
	if err != nil || len(dbs.Items) != 0 {
		t.Fatalf("Databases.List proj-b = %+v, %v, want none", dbs, err)
	}

	if _, err := svc.Instances.Delete("proj-b", "iso").Context(ctx).Do(); err != nil {
		t.Fatalf("Delete in proj-b: %v", err)
	}

	if _, err := svc.Databases.Get("proj-a", "iso", "app").Context(ctx).Do(); err != nil {
		t.Fatalf("proj-a lost its database to a delete in proj-b: %v", err)
	}
}

// TestSDKCloudSQLRestoreBackupAcrossProjects pins that a backup run of another
// project is restored only when restoreBackupContext.project names it.
func TestSDKCloudSQLRestoreBackupAcrossProjects(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	svc, _ := newSDKClient(t, config.WithClock(clock))
	ctx := context.Background()

	insertInstance(t, svc, "proj-a", "src")
	insertInstance(t, svc, "proj-b", "dst")

	op, err := svc.BackupRuns.Insert("proj-a", "src", &sqladmin.BackupRun{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("BackupRuns.Insert: %v", err)
	}

	id, err := strconv.ParseInt(op.TargetId, 10, 64)
	if err != nil {
		t.Fatalf("backup run id %q: %v", op.TargetId, err)
	}

	restore := func(project string) (*sqladmin.Operation, error) {
		return svc.Instances.RestoreBackup("proj-b", "dst", &sqladmin.InstancesRestoreBackupRequest{
			RestoreBackupContext: &sqladmin.RestoreBackupContext{BackupRunId: id, InstanceId: "src", Project: project},
		}).Context(ctx).Do()
	}

	_, err = restore("")
	wantAPIError(t, "restore without the source project", err, http.StatusNotFound, "notFound")

	got, err := restore("proj-a")
	if err != nil {
		t.Fatalf("restore from proj-a: %v", err)
	}

	if got.BackupContext == nil || got.BackupContext.BackupId != id {
		t.Fatalf("restore operation backupContext = %+v, want backupId %d", got.BackupContext, id)
	}
}
