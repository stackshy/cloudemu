package spanner_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	longrunningpb "cloud.google.com/go/longrunning/autogen/longrunningpb"
	database "cloud.google.com/go/spanner/admin/database/apiv1"
	"cloud.google.com/go/spanner/admin/database/apiv1/databasepb"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	sp "google.golang.org/api/spanner/v1"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stackshy/cloudemu/v2/config"
	spannerprovider "github.com/stackshy/cloudemu/v2/providers/gcp/spanner"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// drain reads every operation, which makes the client protojson-decode each one
// and resolves its metadata and response against the real proto types.
func drain(t *testing.T, it *database.OperationIterator) int {
	t.Helper()

	n := 0

	for {
		op, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return n
		}

		if err != nil {
			t.Fatalf("list operations: %v", err)
		}

		checkOperation(t, op)

		n++
	}
}

func checkOperation(t *testing.T, op *longrunningpb.Operation) {
	t.Helper()

	if _, err := op.GetMetadata().UnmarshalNew(); err != nil {
		t.Fatalf("%s metadata: %v", op.GetName(), err)
	}

	if _, err := op.GetResponse().UnmarshalNew(); err != nil {
		t.Fatalf("%s response: %v", op.GetName(), err)
	}
}

func TestRESTProtoClient(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(clock), config.WithProjectID(project))
	store := spannerprovider.New(opts, operations.New(opts.Clock, operations.Limits{}))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Spanner: store}))
	t.Cleanup(ts.Close)

	svc, err := sp.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	instance, db := seedDatabase(t, svc)

	client, err := database.NewDatabaseAdminRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("NewDatabaseAdminRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	update, err := client.UpdateDatabase(ctx, &databasepb.UpdateDatabaseRequest{
		Database:   &databasepb.Database{Name: db, EnableDropProtection: true},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"enable_drop_protection"}},
	})
	if err != nil {
		t.Fatalf("UpdateDatabase: %v", err)
	}

	got, err := update.Wait(ctx)
	if err != nil || !got.GetEnableDropProtection() {
		t.Fatalf("UpdateDatabase wait: %v %v", err, got)
	}

	ddl, err := client.UpdateDatabaseDdl(ctx, &databasepb.UpdateDatabaseDdlRequest{
		Database: db, Statements: []string{"CREATE ROLE reader"},
	})
	if err != nil {
		t.Fatalf("UpdateDatabaseDdl: %v", err)
	}

	if err := ddl.Wait(ctx); err != nil {
		t.Fatalf("UpdateDatabaseDdl wait: %v", err)
	}

	backup, err := client.CreateBackup(ctx, &databasepb.CreateBackupRequest{
		Parent: instance, BackupId: "b1",
		Backup: &databasepb.Backup{Database: db, ExpireTime: timestamppb.New(clock.Now().Add(24 * time.Hour))},
	})
	if err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	if _, err := backup.Wait(ctx); err != nil {
		t.Fatalf("CreateBackup wait: %v", err)
	}

	restore, err := client.RestoreDatabase(ctx, &databasepb.RestoreDatabaseRequest{
		Parent: instance, DatabaseId: "copy",
		Source: &databasepb.RestoreDatabaseRequest_Backup{Backup: instance + "/backups/b1"},
	})
	if err != nil {
		t.Fatalf("RestoreDatabase: %v", err)
	}

	if _, err := restore.Wait(ctx); err != nil {
		t.Fatalf("RestoreDatabase wait: %v", err)
	}

	if n := drain(t, client.ListDatabaseOperations(ctx, &databasepb.ListDatabaseOperationsRequest{Parent: instance})); n != 4 {
		t.Fatalf("database operations = %d, want 4", n)
	}

	if n := drain(t, client.ListBackupOperations(ctx, &databasepb.ListBackupOperationsRequest{Parent: instance})); n != 1 {
		t.Fatalf("backup operations = %d, want 1", n)
	}
}
