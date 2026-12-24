package spanner_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	sp "google.golang.org/api/spanner/v1"
)

func wantStatus(t *testing.T, err error, code int) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != code {
		t.Fatalf("error = %v, want HTTP %d", err, code)
	}
}

func seedDatabase(t *testing.T, svc *sp.Service) (instance, database string) {
	t.Helper()

	instance = "projects/" + project + "/instances/orders"
	database = instance + "/databases/catalog"

	if _, err := svc.Projects.Instances.Create("projects/"+project, &sp.CreateInstanceRequest{
		InstanceId: "orders", Instance: &sp.Instance{Config: cfgURL, DisplayName: "Orders", NodeCount: 1},
	}).Do(); err != nil {
		t.Fatalf("Instances.Create: %v", err)
	}

	if _, err := svc.Projects.Instances.Databases.Create(instance, &sp.CreateDatabaseRequest{
		CreateStatement: "CREATE DATABASE `catalog`",
	}).Do(); err != nil {
		t.Fatalf("Databases.Create: %v", err)
	}

	return instance, database
}

func TestSDKOperationsAndPaging(t *testing.T) {
	svc, _ := newServer(t)
	instance, database := seedDatabase(t, svc)

	op, err := svc.Projects.Instances.Databases.UpdateDdl(database, &sp.UpdateDatabaseDdlRequest{
		Statements: []string{"CREATE ROLE reader"}, OperationId: "add_reader",
	}).Do()
	if err != nil || op.Name != database+"/operations/add_reader" {
		t.Fatalf("UpdateDdl: %v %+v", err, op)
	}

	got, err := svc.Projects.Instances.Databases.Operations.Get(op.Name).Do()
	if err != nil {
		t.Fatalf("Operations.Get: %v", err)
	}

	var meta, resp map[string]any
	if json.Unmarshal(got.Metadata, &meta) != nil || json.Unmarshal(got.Response, &resp) != nil {
		t.Fatalf("operation payload: %s %s", got.Metadata, got.Response)
	}

	if meta["@type"] != "type.googleapis.com/google.spanner.admin.database.v1.UpdateDatabaseDdlMetadata" ||
		resp["@type"] != "type.googleapis.com/google.protobuf.Empty" {
		t.Fatalf("types: %v %v", meta, resp)
	}

	dbOps, err := svc.Projects.Instances.DatabaseOperations.List(instance).Do()
	if err != nil || len(dbOps.Operations) != 2 || dbOps.Operations[0].Name != op.Name {
		t.Fatalf("DatabaseOperations.List: %v %+v", err, dbOps)
	}

	insOps, err := svc.Projects.Instances.Operations.List(instance + "/operations").Do()
	if err != nil || len(insOps.Operations) != 1 {
		t.Fatalf("Instances.Operations.List: %v %+v", err, insOps)
	}

	if _, err := svc.Projects.Instances.Databases.Create(instance, &sp.CreateDatabaseRequest{
		CreateStatement: "CREATE DATABASE second",
	}).Do(); err != nil {
		t.Fatalf("create second: %v", err)
	}

	page, err := svc.Projects.Instances.Databases.List(instance).PageSize(1).Do()
	if err != nil || len(page.Databases) != 1 || page.NextPageToken == "" {
		t.Fatalf("page 1: %v %+v", err, page)
	}

	page, err = svc.Projects.Instances.Databases.List(instance).PageSize(1).PageToken(page.NextPageToken).Do()
	if err != nil || len(page.Databases) != 1 || page.NextPageToken != "" {
		t.Fatalf("page 2: %v %+v", err, page)
	}

	_, err = svc.Projects.Instances.Databases.List(instance).PageToken("!!").Do()
	wantStatus(t, err, 400)

	roles, err := svc.Projects.Instances.Databases.DatabaseRoles.List(database).Do()
	if err != nil || len(roles.DatabaseRoles) != 4 {
		t.Fatalf("roles: %v %+v", err, roles)
	}

	_, err = svc.Projects.Instances.Databases.Sessions.Create(database, &sp.CreateSessionRequest{}).Do()
	wantStatus(t, err, 501)
}

func TestSDKBackupsAndDropProtection(t *testing.T) {
	svc, _ := newServer(t)
	instance, database := seedDatabase(t, svc)
	expire := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	op, err := svc.Projects.Instances.Backups.Create(instance, &sp.Backup{Database: database, ExpireTime: expire}).
		BackupId("b1").Do()
	if err != nil || !op.Done {
		t.Fatalf("Backups.Create: %v", err)
	}

	backup := instance + "/backups/b1"

	ops, err := svc.Projects.Instances.BackupOperations.List(instance).Do()
	if err != nil || len(ops.Operations) != 1 {
		t.Fatalf("BackupOperations.List: %v %+v", err, ops)
	}

	if _, err := svc.Projects.Instances.Backups.Copy(instance, &sp.CopyBackupRequest{
		BackupId: "b2", SourceBackup: backup, ExpireTime: expire,
	}).Do(); err != nil {
		t.Fatalf("Backups.Copy: %v", err)
	}

	list, err := svc.Projects.Instances.Backups.List(instance).Filter("name:b2").Do()
	if err != nil || len(list.Backups) != 1 {
		t.Fatalf("Backups.List: %v %+v", err, list)
	}

	moved := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	patched, err := svc.Projects.Instances.Backups.Patch(backup, &sp.Backup{ExpireTime: moved}).UpdateMask("expire_time").Do()
	if err != nil || patched.ExpireTime != moved {
		t.Fatalf("Backups.Patch: %v %+v", err, patched)
	}

	if _, err := svc.Projects.Instances.Databases.Restore(instance, &sp.RestoreDatabaseRequest{
		DatabaseId: "copy", Backup: backup,
	}).Do(); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if _, err := svc.Projects.Instances.Databases.Patch(database, &sp.Database{EnableDropProtection: true}).
		UpdateMask("enable_drop_protection").Do(); err != nil {
		t.Fatalf("Databases.Patch: %v", err)
	}

	_, err = svc.Projects.Instances.Databases.DropDatabase(database).Do()
	wantStatus(t, err, 400)

	_, err = svc.Projects.Instances.Delete(instance).Do()
	wantStatus(t, err, 400)

	for _, b := range []string{backup, instance + "/backups/b2"} {
		if _, err := svc.Projects.Instances.Backups.Delete(b).Do(); err != nil {
			t.Fatalf("Backups.Delete: %v", err)
		}
	}

	_, err = svc.Projects.Instances.Backups.Get(backup).Do()
	wantStatus(t, err, 404)
}

func TestSDKInstanceConfigs(t *testing.T) {
	svc, _ := newServer(t)
	seen := 0

	err := svc.Projects.InstanceConfigs.List("projects/"+project).PageSize(10).Pages(context.Background(),
		func(page *sp.ListInstanceConfigsResponse) error {
			seen += len(page.InstanceConfigs)
			return nil
		})
	if err != nil || seen != 72 {
		t.Fatalf("InstanceConfigs.List: %d (%v)", seen, err)
	}

	cfg, err := svc.Projects.InstanceConfigs.Get(cfgURL).Do()
	if err != nil || len(cfg.Replicas) != 3 || cfg.QuorumType != "REGION" {
		t.Fatalf("InstanceConfigs.Get: %v %+v", err, cfg)
	}

	inst, err := svc.Projects.Instances.Create("projects/"+project, &sp.CreateInstanceRequest{
		InstanceId: "ent", Instance: &sp.Instance{Config: cfgURL, DisplayName: "Enterprise", ProcessingUnits: 100},
	}).Do()
	if err != nil || !inst.Done {
		t.Fatalf("Create: %v", err)
	}

	got, err := svc.Projects.Instances.Get("projects/" + project + "/instances/ent").Do()
	if err != nil || got.Edition != "STANDARD" || got.InstanceType != "PROVISIONED" {
		t.Fatalf("Get: %v %+v", err, got)
	}
}
