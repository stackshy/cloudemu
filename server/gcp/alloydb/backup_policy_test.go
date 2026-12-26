package alloydb_test

import (
	"context"
	"reflect"
	"testing"

	alloydb "google.golang.org/api/alloydb/v1"
)

// newSettingsCluster creates cluster c1 with a full automated backup policy.
func newSettingsCluster(t *testing.T, svc *alloydb.Service) string {
	t.Helper()

	if _, err := svc.Projects.Locations.Clusters.Create(parent(), &alloydb.Cluster{
		DatabaseVersion: "POSTGRES_15", Labels: map[string]string{"env": "prod"},
		AutomatedBackupPolicy: &alloydb.AutomatedBackupPolicy{
			Enabled: true, BackupWindow: "1800s", Labels: map[string]string{"kind": "auto"},
			QuantityBasedRetention: &alloydb.QuantityBasedRetention{Count: 5},
			EncryptionConfig:       &alloydb.EncryptionConfig{KmsKeyName: "projects/p/locations/l/keyRings/r/cryptoKeys/k"},
			WeeklySchedule: &alloydb.WeeklySchedule{
				DaysOfWeek: []string{"MONDAY", "FRIDAY"}, StartTimes: []*alloydb.GoogleTypeTimeOfDay{{Hours: 23}},
			},
		},
	}).ClusterId("c1").Context(context.Background()).Do(); err != nil {
		t.Fatalf("Clusters.Create: %v", err)
	}

	return parent() + "/clusters/c1"
}

func getPolicy(t *testing.T, svc *alloydb.Service, cluster string) *alloydb.AutomatedBackupPolicy {
	t.Helper()

	got, err := svc.Projects.Locations.Clusters.Get(cluster).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Clusters.Get: %v", err)
	}

	return got.AutomatedBackupPolicy
}

// patchPolicy updates the fields of the cluster's backup policy that mask names.
func patchPolicy(t *testing.T, svc *alloydb.Service, cluster, mask string, policy *alloydb.AutomatedBackupPolicy) error {
	t.Helper()

	_, err := svc.Projects.Locations.Clusters.Patch(cluster, &alloydb.Cluster{AutomatedBackupPolicy: policy}).
		UpdateMask(mask).Context(context.Background()).Do()

	return err
}

func TestSDKAutomatedBackupPolicyRoundTrip(t *testing.T) {
	svc := newSDKClient(t)
	cluster := newSettingsCluster(t, svc)

	got := getPolicy(t, svc, cluster)
	if !got.Enabled || got.BackupWindow != "1800s" || got.Labels["kind"] != "auto" || got.Location != testLocation {
		t.Errorf("policy = %+v, want enabled, 1800s, label kind=auto and the cluster's location", got)
	}

	if got.QuantityBasedRetention == nil || got.QuantityBasedRetention.Count != 5 {
		t.Errorf("quantityBasedRetention = %+v, want count 5", got.QuantityBasedRetention)
	}

	if got.EncryptionConfig == nil || got.EncryptionConfig.KmsKeyName == "" {
		t.Errorf("encryptionConfig = %+v, want the key sent", got.EncryptionConfig)
	}

	if s := got.WeeklySchedule; s == nil || !reflect.DeepEqual(s.DaysOfWeek, []string{"MONDAY", "FRIDAY"}) ||
		len(s.StartTimes) != 1 || s.StartTimes[0].Hours != 23 {
		t.Errorf("weeklySchedule = %+v, want MONDAY and FRIDAY at 23", got.WeeklySchedule)
	}
}

func TestSDKAutomatedBackupPolicyUpdate(t *testing.T) {
	svc := newSDKClient(t)
	cluster := newSettingsCluster(t, svc)

	// A path below the policy changes only that field.
	if err := patchPolicy(t, svc, cluster, "automated_backup_policy.backup_window",
		&alloydb.AutomatedBackupPolicy{BackupWindow: "7200s"}); err != nil {
		t.Fatalf("patch the window: %v", err)
	}

	got := getPolicy(t, svc, cluster)
	if got.BackupWindow != "7200s" || !got.Enabled || got.QuantityBasedRetention == nil {
		t.Errorf("policy after a window patch = %+v, want 7200s and the rest kept", got)
	}

	// Naming the policy replaces it, with the documented default window of one hour.
	if err := patchPolicy(t, svc, cluster, "automatedBackupPolicy", &alloydb.AutomatedBackupPolicy{
		Enabled: true, TimeBasedRetention: &alloydb.TimeBasedRetention{RetentionPeriod: "604800s"},
	}); err != nil {
		t.Fatalf("replace the policy: %v", err)
	}

	got = getPolicy(t, svc, cluster)
	if got.BackupWindow != "3600s" || got.QuantityBasedRetention != nil || got.WeeklySchedule != nil ||
		got.TimeBasedRetention == nil || got.TimeBasedRetention.RetentionPeriod != "604800s" {
		t.Errorf("replaced policy = %+v, want 3600s and only the time-based retention", got)
	}

	// A mask without the policy leaves it.
	if err := patchPolicy(t, svc, cluster, "labels", nil); err != nil {
		t.Fatalf("patch the labels: %v", err)
	}

	if got = getPolicy(t, svc, cluster); got.TimeBasedRetention == nil {
		t.Errorf("policy after a labels patch = %+v, want it kept", got)
	}
}

func TestSDKAutomatedBackupPolicyRejected(t *testing.T) {
	svc := newSDKClient(t)
	cluster := newSettingsCluster(t, svc)

	for name, policy := range map[string]*alloydb.AutomatedBackupPolicy{
		"window under five minutes": {BackupWindow: "299s"},
		"window without a unit":     {BackupWindow: "3600"},
		"both retentions": {
			QuantityBasedRetention: &alloydb.QuantityBasedRetention{Count: 1},
			TimeBasedRetention:     &alloydb.TimeBasedRetention{RetentionPeriod: "86400s"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertStatus(t, patchPolicy(t, svc, cluster, "automatedBackupPolicy", policy), 400)
		})
	}
}
