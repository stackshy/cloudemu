package alloydb_test

import (
	"context"
	"testing"

	alloydb "google.golang.org/api/alloydb/v1"
)

func TestSDKBackupDescriptionRoundTrip(t *testing.T) {
	svc, ctx := newSDKClient(t), context.Background()
	backups := svc.Projects.Locations.Backups
	cluster := newSettingsCluster(t, svc)
	name := parent() + "/backups/b1"

	if _, err := backups.Create(parent(), &alloydb.Backup{
		ClusterName: cluster, Description: "before the upgrade", DisplayName: "Upgrade", Labels: map[string]string{"env": "prod"},
	}).BackupId("b1").Context(ctx).Do(); err != nil {
		t.Fatalf("Backups.Create: %v", err)
	}

	wantBackup := func(step, description, displayName, env string) {
		t.Helper()

		got, err := backups.Get(name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Backups.Get: %v", err)
		}

		if got.Description != description || got.DisplayName != displayName || got.Labels["env"] != env {
			t.Errorf("%s: description %q displayName %q labels %v, want %q, %q and env=%q",
				step, got.Description, got.DisplayName, got.Labels, description, displayName, env)
		}
	}

	wantBackup("create", "before the upgrade", "Upgrade", "prod")

	op, err := backups.Patch(name, &alloydb.Backup{Description: "kept"}).UpdateMask("description").Context(ctx).Do()
	if err != nil || !op.Done {
		t.Fatalf("Backups.Patch: %+v, %v; want a done operation", op, err)
	}

	wantBackup("masked", "kept", "Upgrade", "prod")

	// Without a mask every field is overwritten.
	if _, err := backups.Patch(name, &alloydb.Backup{DisplayName: "Archive"}).Context(ctx).Do(); err != nil {
		t.Fatalf("Backups.Patch without a mask: %v", err)
	}

	wantBackup("unmasked", "", "Archive", "")

	_, err = backups.Patch(parent()+"/backups/missing", &alloydb.Backup{}).Context(ctx).Do()
	assertStatus(t, err, 404)
}
