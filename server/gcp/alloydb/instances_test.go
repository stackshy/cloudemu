package alloydb_test

import (
	"context"
	"reflect"
	"testing"

	alloydb "google.golang.org/api/alloydb/v1"
)

func TestSDKInstanceDatabaseFlagsRoundTrip(t *testing.T) {
	svc, ctx := newSDKClient(t), context.Background()
	instances := svc.Projects.Locations.Clusters.Instances
	cluster := newSettingsCluster(t, svc)
	name := cluster + "/instances/i1"

	if _, err := instances.Create(cluster, &alloydb.Instance{
		InstanceType: "PRIMARY", DatabaseFlags: map[string]string{"max_connections": "500"}, Labels: map[string]string{"env": "prod"},
	}).InstanceId("i1").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.Create: %v", err)
	}

	wantFlags := func(step string, want map[string]string) {
		t.Helper()

		got, err := instances.Get(name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Instances.Get: %v", err)
		}

		if !reflect.DeepEqual(got.DatabaseFlags, want) || got.Labels["env"] != "prod" {
			t.Errorf("%s: flags %v labels %v, want flags %v and the label kept", step, got.DatabaseFlags, got.Labels, want)
		}
	}

	wantFlags("create", map[string]string{"max_connections": "500"})

	if _, err := instances.Patch(name, &alloydb.Instance{DatabaseFlags: map[string]string{"log_statement": "ddl"}}).
		UpdateMask("databaseFlags").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.Patch: %v", err)
	}

	wantFlags("replace", map[string]string{"log_statement": "ddl"})

	if _, err := instances.Patch(name, &alloydb.Instance{}).UpdateMask("database_flags").Context(ctx).Do(); err != nil {
		t.Fatalf("Instances.Patch: %v", err)
	}

	wantFlags("clear", nil)
}
