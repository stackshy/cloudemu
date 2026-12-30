package spanner_test

import (
	"strings"
	"testing"
	"time"

	sp "google.golang.org/api/spanner/v1"
)

const adminType = "type.googleapis.com/google.spanner.admin.database.v1."

// The operation filters are the ones `gcloud spanner operations list --type`
// sends, and the examples in the list references.
func TestSDKListFilters(t *testing.T) {
	svc, _ := newServer(t)
	instance, database := seedDatabase(t, svc)
	expire := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	if _, err := svc.Projects.Instances.Databases.UpdateDdl(database, &sp.UpdateDatabaseDdlRequest{
		Statements: []string{"CREATE ROLE reader"},
	}).Do(); err != nil {
		t.Fatalf("UpdateDdl: %v", err)
	}

	if _, err := svc.Projects.Instances.Backups.Create(instance, &sp.Backup{Database: database, ExpireTime: expire}).
		BackupId("howl").Do(); err != nil {
		t.Fatalf("Backups.Create: %v", err)
	}

	if _, err := svc.Projects.Instances.Backups.Copy(instance, &sp.CopyBackupRequest{
		BackupId: "copied", SourceBackup: instance + "/backups/howl", ExpireTime: expire,
	}).Do(); err != nil {
		t.Fatalf("Backups.Copy: %v", err)
	}

	if _, err := svc.Projects.Instances.Databases.Restore(instance, &sp.RestoreDatabaseRequest{
		DatabaseId: "restored", Backup: instance + "/backups/howl",
	}).Do(); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	typed := "metadata.@type:" + adminType

	for filter, want := range map[string]int{
		"": 3,
		"(" + typed + "OptimizeRestoredDatabaseMetadata) OR (" + typed + "RestoreDatabaseMetadata)": 1,
		typed + "CreateDatabaseMetadata":    1,
		typed + "UpdateDatabaseDdlMetadata": 1,
		typed + "ChangeQuorumMetadata":      0,
		"done:true":                         3,
		"NOT done:true":                     0,
		"(metadata.@type=" + adminType + "RestoreDatabaseMetadata) AND (metadata.source_type:BACKUP) AND " +
			"(metadata.backup_info.backup:howl) AND (metadata.name:restored) AND " +
			`(metadata.progress.start_time < "2026-03-28T14:50:00Z")`: 1,
		"(metadata.@type=" + adminType + "RestoreDatabaseMetadata) AND (error:*)": 0,
	} {
		got, err := svc.Projects.Instances.DatabaseOperations.List(instance).Filter(filter).Do()
		if err != nil || len(got.Operations) != want {
			t.Errorf("databaseOperations %q: %v, got %d want %d", filter, err, len(got.Operations), want)
		}
	}

	created := "(metadata.@type=" + adminType + "CreateBackupMetadata)"
	copied := "(metadata.@type=" + adminType + "CopyBackupMetadata)"

	for filter, want := range map[string]int{
		"":                                     2,
		`metadata.database:"` + database + `"`: 1, // --type=BACKUP --database
		created + " AND metadata.database:catalog":                                                                1,
		copied + " AND (metadata.source_backup:how)":                                                              1,
		"(" + created + " AND (metadata.database:catalog)) OR (" + copied + " AND (metadata.source_backup:howl))": 2,
		"(metadata.name:howl) AND (error:*)":                                                                      0,
	} {
		got, err := svc.Projects.Instances.BackupOperations.List(instance).Filter(filter).Do()
		if err != nil || len(got.Operations) != want {
			t.Errorf("backupOperations %q: %v, got %d want %d", filter, err, len(got.Operations), want)
		}
	}

	for filter, want := range map[string]int{
		"name:HOWL":                   1,
		"database:catalog":            2,
		`database="` + database + `"`: 2,
		"state:CREATING":              0,
		"state:READY":                 2,
		`(name:howl) AND (create_time < "2025-03-28T14:50:00Z")`: 1,
		`expire_time < "2025-01-28T14:50:00Z"`:                   0,
		"size_bytes > 10000000000":                               0,
		"backup_schedules:daily":                                 0,
	} {
		got, err := svc.Projects.Instances.Backups.List(instance).Filter(filter).Do()
		if err != nil || len(got.Backups) != want {
			t.Errorf("backups %q: %v, got %d want %d", filter, err, len(got.Backups), want)
		}
	}

	_, err := svc.Projects.Instances.Backups.List(instance).Filter("colour:red").Do()
	wantStatus(t, err, 400)

	if _, err := svc.Projects.Instances.InstancePartitionOperations.List(instance).Do(); err != nil {
		t.Errorf("instancePartitionOperations: %v", err)
	}
}

func TestSDKOperationFilterErrors(t *testing.T) {
	svc, _ := newServer(t)
	instance, _ := seedDatabase(t, svc)

	for _, filter := range []string{"colour:red", "(done:true", "metadata.@type:", "done:true OR", "NOT"} {
		_, err := svc.Projects.Instances.DatabaseOperations.List(instance).Filter(filter).Do()
		wantStatus(t, err, 400)
	}

	got, err := svc.Projects.Instances.DatabaseOperations.List(instance).Filter("done:false").Do()
	if err != nil || len(got.Operations) != 0 {
		t.Fatalf("done:false: %v %+v", err, got)
	}
}

// Real Spanner takes update masks in either case style.
func TestSDKSnakeCaseInstanceMask(t *testing.T) {
	svc, _ := newServer(t)
	instance, _ := seedDatabase(t, svc)

	if _, err := svc.Projects.Instances.Patch(instance, &sp.UpdateInstanceRequest{
		FieldMask: "display_name,processing_units,labels",
		Instance:  &sp.Instance{DisplayName: "Orders two", ProcessingUnits: 2000, Labels: map[string]string{"env": "dev"}},
	}).Do(); err != nil {
		t.Fatalf("Instances.Patch: %v", err)
	}

	got, err := svc.Projects.Instances.Get(instance).Do()
	if err != nil || got.DisplayName != "Orders two" || got.ProcessingUnits != 2000 || got.Labels["env"] != "dev" {
		t.Fatalf("after patch: %v %+v", err, got)
	}
}

func TestSDKRestoreRulesAndDropWithBackups(t *testing.T) {
	svc, _ := newServer(t)
	instance, database := seedDatabase(t, svc)
	backup := instance + "/backups/b1"

	if _, err := svc.Projects.Instances.Backups.Create(instance, &sp.Backup{
		Database: database, ExpireTime: time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}).BackupId("b1").Do(); err != nil {
		t.Fatalf("Backups.Create: %v", err)
	}

	for id, cfg := range map[string]string{
		"projects/elsewhere/instances/target":   "projects/elsewhere/instanceConfigs/regional-us-central1",
		"projects/" + project + "/instances/eu": "projects/" + project + "/instanceConfigs/regional-europe-west1",
	} {
		parent, name, _ := strings.Cut(id, "/instances/")
		if _, err := svc.Projects.Instances.Create(parent, &sp.CreateInstanceRequest{
			InstanceId: name, Instance: &sp.Instance{Config: cfg, DisplayName: "Target " + name, NodeCount: 1},
		}).Do(); err != nil {
			t.Fatalf("Instances.Create %s: %v", id, err)
		}

		_, err := svc.Projects.Instances.Databases.Restore(id, &sp.RestoreDatabaseRequest{DatabaseId: "copy", Backup: backup}).Do()
		wantStatus(t, err, 400)
	}

	// Dropping a database keeps its backups until they expire.
	if _, err := svc.Projects.Instances.Databases.DropDatabase(database).Do(); err != nil {
		t.Fatalf("DropDatabase: %v", err)
	}

	if _, err := svc.Projects.Instances.Backups.Get(backup).Do(); err != nil {
		t.Fatalf("backup after drop: %v", err)
	}
}
