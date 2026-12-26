package alloydb

import (
	"context"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func policyOf(t *testing.T, m *Mock) *rdsdriver.AlloyDBAutomatedBackupPolicy {
	t.Helper()

	info, err := m.AlloyDBClusterInfo(context.Background(), "c1")
	requireNoError(t, err)

	return info.AutomatedBackupPolicy
}

// newPolicyCluster creates cluster c1 with a backup policy.
func newPolicyCluster(t *testing.T) *Mock {
	t.Helper()

	m := newTestMock()
	_, err := m.CreateAlloyDBCluster(context.Background(), rdsdriver.AlloyDBClusterConfig{
		ID: "c1", Location: "europe-west1", AutomatedBackupEnabled: true,
		AutomatedBackupPolicy: &rdsdriver.AlloyDBAutomatedBackupPolicy{
			Labels: map[string]string{"kind": "auto"}, RetentionCount: 5, KMSKeyName: "key",
			WeeklySchedule: &rdsdriver.AlloyDBWeeklySchedule{
				DaysOfWeek: []string{"MONDAY"}, StartTimes: []rdsdriver.AlloyDBTimeOfDay{{Hours: 23}},
			},
		},
	})
	requireNoError(t, err)

	return m
}

func TestAutomatedBackupPolicyDefaultsAndCopies(t *testing.T) {
	m := newPolicyCluster(t)

	got := policyOf(t, m)
	assertEqual(t, "3600s", got.BackupWindow)
	assertEqual(t, "europe-west1", got.Location)
	assertEqual(t, int64(5), got.RetentionCount)

	got.Labels["kind"], got.WeeklySchedule.DaysOfWeek[0] = "mutated", "mutated"

	got = policyOf(t, m)
	assertEqual(t, "auto", got.Labels["kind"])
	assertEqual(t, "MONDAY", got.WeeklySchedule.DaysOfWeek[0])
}

func TestAutomatedBackupPolicyFieldUpdate(t *testing.T) {
	m, ctx := newPolicyCluster(t), context.Background()

	_, err := m.ModifyCluster(ctx, "c1", rdsdriver.ModifyInstanceInput{AutomatedBackup: &rdsdriver.AlloyDBAutomatedBackupUpdate{
		Policy: &rdsdriver.AlloyDBAutomatedBackupPolicy{RetentionPeriod: "86400s", BackupWindow: "600s"},
		Fields: []string{"enabled", "backupWindow", "location", "encryptionConfig", "labels", "weeklySchedule", "timeBasedRetention"},
	}})
	requireNoError(t, err)

	want := rdsdriver.AlloyDBAutomatedBackupPolicy{BackupWindow: "600s", Location: "europe-west1", RetentionPeriod: "86400s"}
	if got := policyOf(t, m); !reflect.DeepEqual(*got, want) {
		t.Errorf("policy = %+v, want %+v", *got, want)
	}

	info, err := m.AlloyDBClusterInfo(ctx, "c1")
	requireNoError(t, err)
	assertEqual(t, false, info.AutomatedBackupEnabled)

	for name, update := range map[string]rdsdriver.AlloyDBAutomatedBackupUpdate{
		"unknown field": {Fields: []string{"color"}},
		"short window":  {Policy: &rdsdriver.AlloyDBAutomatedBackupPolicy{BackupWindow: "1s"}},
		"bad window":    {Policy: &rdsdriver.AlloyDBAutomatedBackupPolicy{BackupWindow: "soon"}},
		"bad period":    {Policy: &rdsdriver.AlloyDBAutomatedBackupPolicy{RetentionPeriod: "soon"}},
		"two retentions": {Policy: &rdsdriver.AlloyDBAutomatedBackupPolicy{
			RetentionCount: 1, RetentionPeriod: "86400s",
		}},
	} {
		if _, err := m.ModifyCluster(ctx, "c1", rdsdriver.ModifyInstanceInput{AutomatedBackup: &update}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	if got := policyOf(t, m); !reflect.DeepEqual(*got, want) {
		t.Errorf("policy after rejected updates = %+v, want %+v", *got, want)
	}

	// An update of the whole policy without one removes it.
	_, err = m.ModifyCluster(ctx, "c1", rdsdriver.ModifyInstanceInput{AutomatedBackup: &rdsdriver.AlloyDBAutomatedBackupUpdate{}})
	requireNoError(t, err)

	if got := policyOf(t, m); got != nil {
		t.Errorf("policy = %+v, want none", got)
	}
}
