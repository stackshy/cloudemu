package cloudsql_test

import (
	"net/http/httptest"
	"reflect"
	"testing"

	"google.golang.org/api/option"
	sqladmin "google.golang.org/api/sqladmin/v1"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSQLOperationAfterRestore: operations are polled and listed the same
// after a restore into a new provider, and a new one gets a new name.
func TestSQLOperationAfterRestore(t *testing.T) {
	const project = "demo"

	ctx := t.Context()
	src, dst := cloudemu.NewGCP(config.WithGCPProjects("demo")), cloudemu.NewGCP(config.WithGCPProjects("demo"))
	before := sqlServiceOf(t, src)

	create, err := before.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: "db1", DatabaseVersion: "POSTGRES_15", Region: "us-central1", Settings: &sqladmin.Settings{Tier: "db-f1-micro"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	backup, err := before.BackupRuns.Insert(project, "db1", &sqladmin.BackupRun{}).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	if backup.BackupContext == nil || backup.BackupContext.BackupId == 0 || backup.TargetProject != project {
		t.Errorf("backup operation = %+v, want its backup run and project", backup)
	}

	restoreInto(t, src, dst)

	after := sqlServiceOf(t, dst)

	for _, want := range []*sqladmin.Operation{create, backup} {
		got, err := after.Operations.Get(project, want.Name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("operation %s after the restore: %v", want.Name, err)
		}

		got.ServerResponse = want.ServerResponse
		if !reflect.DeepEqual(got, want) {
			t.Errorf("operation after the restore = %+v, want %+v", got, want)
		}
	}

	restart, err := after.Instances.Restart(project, "db1").Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	list, err := after.Operations.List(project).Instance("db1").Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(list.Items))
	for _, op := range list.Items {
		names = append(names, op.Name)
	}

	if want := []string{restart.Name, backup.Name, create.Name}; !reflect.DeepEqual(names, want) {
		t.Errorf("operations of db1 = %v, want newest first %v", names, want)
	}

	if _, err := after.Operations.Get("other", create.Name).Context(ctx).Do(); err == nil {
		t.Error("an operation is served in another project")
	}
}

func sqlServiceOf(t *testing.T, p *gcp.Provider) *sqladmin.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := sqladmin.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

func restoreInto(t *testing.T, src, dst *gcp.Provider) {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Export(t.Context(), map[string]persist.Services{"gcp": from}, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Restore(t.Context(), snap, map[string]persist.Services{"gcp": to}); err != nil {
		t.Fatal(err)
	}
}
