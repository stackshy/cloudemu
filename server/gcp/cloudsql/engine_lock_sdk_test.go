package cloudsql_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/option"
	sqladmin "google.golang.org/api/sqladmin/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestSDKListWhileEngineRuns lists the instances while the engine still drops
// the database of one that is being deleted.
func TestSDKListWhileEngineRuns(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithDatabaseEngine(rec.Database()))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{CloudSQL: cloud.CloudSQL}))
	t.Cleanup(ts.Close)

	svc, err := sqladmin.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("sqladmin.NewService: %v", err)
	}

	const project = "mock-project"

	if _, err := svc.Instances.Insert(project, &sqladmin.DatabaseInstance{
		Name: "orders", DatabaseVersion: "POSTGRES_15", Region: "us-central1", RootPassword: "secret-pass",
		Settings: &sqladmin.Settings{Tier: "db-custom-2-8192"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.Insert: %v", err)
	}

	rec.During(t, "database.Deprovision", func() error {
		_, err := svc.Instances.Delete(project, "orders").Context(ctx).Do()

		return err
	}, func() error {
		_, err := svc.Instances.List(project).Context(ctx).Do()

		return err
	})
}
