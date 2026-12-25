package rds

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func maintenanceRig(start time.Time) (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(start)
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"),
	)

	return New(opts), fc
}

func TestModifyInstanceAppliesAtMaintenanceWindow(t *testing.T) {
	// 2025-01-05 is a Sunday; default window is sun:05:00-sun:05:30 UTC.
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 50, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "db1",
		Engine:           "mysql",
		MasterUsername:   "admin",
		InstanceClass:    "db.t3.micro",
		AllocatedStorage: 20,
	})
	requireNoError(t, err)

	out, err := m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{
		InstanceClass:    "db.t3.large",
		AllocatedStorage: 50,
		ApplyImmediately: false,
	})
	requireNoError(t, err)
	assertEqual(t, "db.t3.micro", out.InstanceClass)

	if out.PendingModifiedValues == nil {
		t.Fatal("expected PendingModifiedValues before window")
	}

	// Before window start: Tick must not apply pending values.
	fc.Advance(9 * time.Minute) // 04:59 UTC
	m.Tick(context.Background(), fc.Now())

	got := describeOne(t, m, "db1")
	assertEqual(t, "db.t3.micro", got.InstanceClass)

	if got.PendingModifiedValues == nil {
		t.Fatal("PendingModifiedValues cleared before maintenance window")
	}

	// At window start (05:00 UTC): Tick applies pending values and clears queue.
	fc.Advance(time.Minute)
	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("expected Tick at window start to report work done")
	}

	got = describeOne(t, m, "db1")
	assertEqual(t, "db.t3.large", got.InstanceClass)
	assertEqual(t, 50, got.AllocatedStorage)

	if got.PendingModifiedValues != nil {
		t.Fatalf("expected PendingModifiedValues cleared after window, got %+v", got.PendingModifiedValues)
	}
}

func TestModifyInstanceAppliesOnWeekWrapWindow(t *testing.T) {
	// 2025-01-04 is Saturday. Window wraps Saturday 23:45 UTC -> Sunday 00:15 UTC.
	m, fc := maintenanceRig(time.Date(2025, 1, 4, 23, 30, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:                         "wrap-db",
		Engine:                     "postgres",
		EngineVersion:              "15.4",
		MasterUsername:             "admin",
		InstanceClass:              "db.t3.micro",
		PreferredMaintenanceWindow: "sat:23:45-sun:00:15",
	})
	requireNoError(t, err)

	_, err = m.ModifyInstance(ctx, "wrap-db", rdsdriver.ModifyInstanceInput{
		EngineVersion:            "16.2",
		AllowMajorVersionUpgrade: true,
		ApplyImmediately:         false,
	})
	requireNoError(t, err)

	// 23:44 UTC: still pending.
	fc.Advance(14 * time.Minute)
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, "15.4", describeOne(t, m, "wrap-db").EngineVersion)

	// Jump to 23:50 UTC (inside week-wrapping window): must apply and switch default PG.
	fc.Advance(6 * time.Minute)
	m.Tick(context.Background(), fc.Now())

	got := describeOne(t, m, "wrap-db")
	assertEqual(t, "16.2", got.EngineVersion)
	assertEqual(t, "default.postgres16", got.DBParameterGroupName)

	if got.PendingModifiedValues != nil {
		t.Fatalf("expected PendingModifiedValues nil after window, got %+v", got.PendingModifiedValues)
	}
}

func TestModifyClusterEngineVersionDeferredAndPropagatesAtWindow(t *testing.T) {
	// 2025-01-05 is Sunday.
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:                         "cl",
		Engine:                     "aurora-postgresql",
		EngineVersion:              "15.4",
		MasterUsername:             "admin",
		PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
	})
	requireNoError(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:                   "cl-1",
		Engine:               "aurora-postgresql",
		EngineVersion:        "15.4",
		ClusterID:            "cl",
		DBParameterGroupName: "default.aurora-postgresql15",
	})
	requireNoError(t, err)

	cl, err := m.ModifyCluster(ctx, "cl", rdsdriver.ModifyInstanceInput{
		EngineVersion:            "16.1",
		AllowMajorVersionUpgrade: true,
		ApplyImmediately:         false,
	})
	requireNoError(t, err)

	// Must remain at 15.4 until the maintenance window.
	assertEqual(t, "15.4", cl.EngineVersion)
	assertEqual(t, "15.4", describeOne(t, m, "cl-1").EngineVersion)

	if cl.PendingModifiedValues == nil || cl.PendingModifiedValues.EngineVersion != "16.1" {
		t.Fatalf("expected cluster PendingModifiedValues.EngineVersion=16.1, got %+v", cl.PendingModifiedValues)
	}

	// Before window: still 15.4.
	fc.Advance(10 * time.Minute) // 04:55 UTC
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, "15.4", describeOne(t, m, "cl-1").EngineVersion)

	// At window start (05:00 UTC): cluster upgrades to 16.1 and propagates to cl-1.
	fc.Advance(5 * time.Minute)
	m.Tick(context.Background(), fc.Now())

	cls, err := m.DescribeClusters(ctx, []string{"cl"})
	requireNoError(t, err)
	assertEqual(t, "16.1", cls[0].EngineVersion)
	assertEqual(t, "default.aurora-postgresql16", cls[0].DBClusterParameterGroupName)

	if cls[0].PendingModifiedValues != nil {
		t.Fatalf("expected cluster PendingModifiedValues cleared, got %+v", cls[0].PendingModifiedValues)
	}

	member := describeOne(t, m, "cl-1")
	assertEqual(t, "16.1", member.EngineVersion)
	assertEqual(t, "default.aurora-postgresql16", member.DBParameterGroupName)
}

func TestMaintenanceWindowValidationBounds(t *testing.T) {
	cases := []struct {
		window    string
		expectErr bool
	}{
		{"", false},
		{"sun:05:00-sun:05:30", false}, // exact 30m minimum
		{"Mon:23:45-Tue:00:15", false}, // case-insensitive + midnight wrap
		{"wed:01:00-thu:01:30", false}, // wed/thu
		{"fri:01:00-fri:01:30", false}, // fri
		{"sat:23:45-sun:00:15", false}, // week wrap 30m
		{"sun:05:00-sun:05:29", true},  // 29m (below 30m minimum)
		{"sun:05:00-sun:05:00", true},  // 0m
		{"sun:24:00-sun:24:30", true},  // invalid hour
		{"sun:23:60-mon:00:30", true},  // invalid minute
		{"sun:5:00-sun:5:30", true},    // non-2-digit hour
		{"foo:05:00-sun:05:30", true},  // invalid weekday
		{"sun:05:00", true},            // missing end
	}

	for _, tc := range cases {
		err := validateMaintenanceWindow(tc.window)
		if tc.expectErr && !cerrors.IsInvalidArgument(err) {
			t.Errorf("window %q: want InvalidArgument, got %v", tc.window, err)
		}

		if !tc.expectErr && err != nil {
			t.Errorf("window %q: unexpected error: %v", tc.window, err)
		}
	}
}

func TestPendingModificationsMergeRescheduleCancelAndPassword(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:                 "merge-db",
		Engine:             "mysql",
		MasterUsername:     "admin",
		MasterUserPassword: "old-password",
		InstanceClass:      "db.t3.micro",
		AllocatedStorage:   20,
	})
	requireNoError(t, err)

	// Step 1: defer InstanceClass + password.
	_, err = m.ModifyInstance(ctx, "merge-db", rdsdriver.ModifyInstanceInput{
		InstanceClass:      "db.t3.large",
		MasterUserPassword: "new-password",
	})
	requireNoError(t, err)

	// Step 2: defer AllocatedStorage without repeating InstanceClass; both must stay pending.
	out, err := m.ModifyInstance(ctx, "merge-db", rdsdriver.ModifyInstanceInput{
		AllocatedStorage:           50,
		PreferredMaintenanceWindow: "sun:04:30-sun:05:00",
	})
	requireNoError(t, err)

	if out.PendingModifiedValues == nil {
		t.Fatal("expected merged PendingModifiedValues")
	}

	assertEqual(t, "db.t3.large", out.PendingModifiedValues.InstanceClass)
	assertEqual(t, 50, out.PendingModifiedValues.AllocatedStorage)
	assertEqual(t, "", out.PendingModifiedValues.MasterUserPassword)
	assertEqual(t, "new-password", m.rootPasswords["merge-db"])

	// Rescheduled to 04:30 UTC: Tick at 04:30 UTC applies all pending changes.
	fc.Advance(30 * time.Minute)
	m.Tick(context.Background(), fc.Now())

	got := describeOne(t, m, "merge-db")
	assertEqual(t, "db.t3.large", got.InstanceClass)
	assertEqual(t, 50, got.AllocatedStorage)
	assertEqual(t, "new-password", m.rootPasswords["merge-db"])

	if got.PendingModifiedValues != nil {
		t.Fatalf("expected PendingModifiedValues nil, got %+v", got.PendingModifiedValues)
	}

	// Step 3: defer then cancel by setting back to current value.
	_, err = m.ModifyInstance(ctx, "merge-db", rdsdriver.ModifyInstanceInput{AllocatedStorage: 80})
	requireNoError(t, err)
	assertEqual(t, 1, len(m.pendingModSchedule))

	actions, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: inst.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 0, len(actions))

	canceled, err := m.ModifyInstance(ctx, "merge-db", rdsdriver.ModifyInstanceInput{AllocatedStorage: 50})
	requireNoError(t, err)

	if canceled.PendingModifiedValues != nil {
		t.Fatalf("expected canceled PendingModifiedValues nil, got %+v", canceled.PendingModifiedValues)
	}

	assertEqual(t, 0, len(m.pendingModSchedule))
}

func TestPendingMaintenanceRenameDeleteAndSnapshotRestore(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 40, 0, 0, time.UTC))
	ctx := context.Background()

	_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:            "orig",
		Engine:        "mysql",
		InstanceClass: "db.t3.micro",
	})
	requireNoError(t, err)

	// Defer resize and rename in the same call.
	renamed, err := m.ModifyInstance(ctx, "orig", rdsdriver.ModifyInstanceInput{
		NewInstanceID: "renamed",
		InstanceClass: "db.t3.large",
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(m.pendingModSchedule))

	if m.pendingModSchedule[renamed.ARN] == nil {
		t.Fatalf("expected pendingModSchedule entry for %q", renamed.ARN)
	}

	// Snapshot before window, restore into fresh mock, advance clock and Tick.
	raw, err := m.Snapshot(ctx, false)
	requireNoError(t, err)

	restored, fc2 := maintenanceRig(time.Date(2025, 1, 5, 4, 40, 0, 0, time.UTC))
	requireNoError(t, restored.Restore(ctx, raw))

	fc2.Advance(20 * time.Minute) // 05:00 UTC
	if !restored.Tick(context.Background(), fc2.Now()) {
		t.Fatal("expected restored mock Tick in window to apply pending modification")
	}

	got := describeOne(t, restored, "renamed")
	assertEqual(t, "db.t3.large", got.InstanceClass)

	// Delete cleans up pending modification schedule on original mock.
	requireNoError(t, m.DeleteInstance(ctx, "renamed"))
	assertEqual(t, 0, len(m.pendingModSchedule))
	_ = fc
}

func TestPendingMaintenanceDeepCopyAndOptInErrors(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:            "cp-db",
		Engine:        "mysql",
		InstanceClass: "db.t3.micro",
	})
	requireNoError(t, err)

	multi := true
	_, err = m.ModifyInstance(ctx, "cp-db", rdsdriver.ModifyInstanceInput{MultiAZ: &multi})
	requireNoError(t, err)

	// Mutating returned PendingModifiedValues.MultiAZ must not corrupt stored state.
	got := describeOne(t, m, "cp-db")
	*got.PendingModifiedValues.MultiAZ = false

	got2 := describeOne(t, m, "cp-db")
	if !*got2.PendingModifiedValues.MultiAZ {
		t.Fatal("PendingModifiedValues aliased stored state")
	}

	// Seed an AWS-scheduled maintenance action to test opt-in / undo-opt-in / state guards.
	autoAfter := nextMaintenanceStart(inst.PreferredMaintenanceWindow, fc.Now())
	m.mu.Lock()
	m.pendingMaint[inst.ARN] = &pendingMaintenanceEntry{
		ResourceARN: inst.ARN,
		ResourceID:  inst.ID,
		Kind:        maintKindInstance,
		Action:      maintActionSystemUpdate,
		Description: "OS security patch",
		OptInStatus: optInNextMaintenance,
		ApplyAt:     autoAfter,
		AutoAfter:   autoAfter,
	}
	m.mu.Unlock()

	// Undo opt-in clears OptInStatus/CurrentApplyDate while keeping AutoAppliedAfterDate.
	res, err := m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInUndo,
	})
	requireNoError(t, err)
	assertEqual(t, "", res.PendingMaintenanceActionDetails[0].OptInStatus)

	if res.PendingMaintenanceActionDetails[0].CurrentApplyDate != nil {
		t.Fatal("expected CurrentApplyDate nil after undo-opt-in")
	}

	// Next-maintenance re-enables OptInStatus.
	res, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInNextMaintenance,
	})
	requireNoError(t, err)
	assertEqual(t, optInNextMaintenance, res.PendingMaintenanceActionDetails[0].OptInStatus)

	// Invalid ApplyAction / OptInType rejected.
	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        "bogus",
		OptInType:          optInImmediate,
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument for bogus ApplyAction, got %v", err)
	}

	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          "bogus",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument for bogus OptInType, got %v", err)
	}

	// Stopped instance rejects ApplyPendingMaintenanceAction with FailedPrecondition.
	requireNoError(t, m.StopInstance(ctx, "cp-db"))
	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInImmediate,
	})
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("want FailedPrecondition for stopped instance, got %v", err)
	}

	// Stopped instance is skipped at window start, then applied once started on next Tick.
	fc.Advance(time.Hour)
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, false, describeOne(t, m, "cp-db").MultiAZ)

	requireNoError(t, m.StartInstance(ctx, "cp-db"))
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, true, describeOne(t, m, "cp-db").MultiAZ)
}

func TestPendingMaintenanceImmediateApplyFiltersAndClusterGuards(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "imm-db",
		Engine:           "mysql",
		InstanceClass:    "db.t3.micro",
		AllocatedStorage: 20,
		StorageType:      "gp2",
	})
	requireNoError(t, err)

	// Defer storage/iops/backup retention -> applied at window Tick.
	_, err = m.ModifyInstance(ctx, "imm-db", rdsdriver.ModifyInstanceInput{
		StorageType:           "gp3",
		BackupRetentionPeriod: 7,
		Iops:                  3000,
	})
	requireNoError(t, err)

	// Seed an AWS-scheduled maintenance action on imm-db to test filters and immediate apply.
	autoAfter := nextMaintenanceStart(inst.PreferredMaintenanceWindow, fc.Now())
	m.mu.Lock()
	m.pendingMaint[inst.ARN] = &pendingMaintenanceEntry{
		ResourceARN: inst.ARN,
		ResourceID:  inst.ID,
		Kind:        maintKindInstance,
		Action:      maintActionSystemUpdate,
		Description: "OS security patch",
		OptInStatus: optInNextMaintenance,
		ApplyAt:     autoAfter,
		AutoAfter:   autoAfter,
	}
	m.mu.Unlock()

	// Filter by db-instance-id and unknown filter.
	byID, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		Filters: map[string][]string{"db-instance-id": {"imm-db"}},
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(byID))

	_, err = m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		Filters: map[string][]string{"bogus": {"x"}},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument for bogus filter, got %v", err)
	}

	_, err = m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: "arn:aws:rds:us-east-1:123456789012:db:missing",
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound for missing ARN, got %v", err)
	}

	res, err := m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInImmediate,
	})
	requireNoError(t, err)
	assertEqual(t, optInImmediate, res.PendingMaintenanceActionDetails[0].OptInStatus)

	// Cluster deferred upgrade -> stopped cluster skipped during Tick -> start -> Tick applies.
	cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:            "imm-cl",
		Engine:        "aurora-postgresql",
		EngineVersion: "15.4",
	})
	requireNoError(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:            "imm-cl-1",
		Engine:        "aurora-postgresql",
		EngineVersion: "15.4",
		ClusterID:     "imm-cl",
	})
	requireNoError(t, err)

	_, err = m.ModifyCluster(ctx, "imm-cl", rdsdriver.ModifyInstanceInput{
		EngineVersion:            "16.1",
		AllowMajorVersionUpgrade: true,
	})
	requireNoError(t, err)

	m.mu.Lock()
	m.pendingMaint[cl.ARN] = &pendingMaintenanceEntry{
		ResourceARN: cl.ARN,
		ResourceID:  cl.ID,
		Kind:        maintKindCluster,
		Action:      maintActionDBUpgrade,
		Description: "Cluster maintenance",
		OptInStatus: optInNextMaintenance,
		ApplyAt:     autoAfter,
		AutoAfter:   autoAfter,
	}
	m.mu.Unlock()

	byCluster, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		Filters: map[string][]string{"db-cluster-id": {cl.ARN}},
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(byCluster))

	requireNoError(t, m.StopCluster(ctx, "imm-cl"))
	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: cl.ARN,
		ApplyAction:        maintActionDBUpgrade,
		OptInType:          optInImmediate,
	})
	if !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("want FailedPrecondition for stopped cluster, got %v", err)
	}

	// Stopped cluster skipped during window Tick.
	fc.Advance(2 * time.Hour)
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, "15.4", describeOne(t, m, "imm-cl-1").EngineVersion)

	requireNoError(t, m.StartCluster(ctx, "imm-cl"))
	m.Tick(context.Background(), fc.Now())
	assertEqual(t, "16.1", describeOne(t, m, "imm-cl-1").EngineVersion)

	got := describeOne(t, m, "imm-db")
	assertEqual(t, "gp3", got.StorageType)
	assertEqual(t, 7, got.BackupRetentionPeriod)
	assertEqual(t, 3000, got.Iops)

	// ApplyImmediately=true flushes any prior pending instance modification too.
	_, err = m.ModifyInstance(ctx, "imm-db", rdsdriver.ModifyInstanceInput{InstanceClass: "db.t3.large"})
	requireNoError(t, err)

	flushed, err := m.ModifyInstance(ctx, "imm-db", rdsdriver.ModifyInstanceInput{
		AllocatedStorage: 60,
		ApplyImmediately: true,
	})
	requireNoError(t, err)
	assertEqual(t, "db.t3.large", flushed.InstanceClass)
	assertEqual(t, 60, flushed.AllocatedStorage)
}

func TestModifyDeferredValuesNotPendingMaintenanceActions(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:                         "pmv-db",
		Engine:                     "mysql",
		InstanceClass:              "db.t3.micro",
		AllocatedStorage:           20,
		PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
	})
	requireNoError(t, err)

	cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:                         "pmv-cl",
		Engine:                     "aurora-postgresql",
		EngineVersion:              "15.4",
		PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
	})
	requireNoError(t, err)

	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:            "pmv-cl-1",
		Engine:        "aurora-postgresql",
		EngineVersion: "15.4",
		ClusterID:     "pmv-cl",
	})
	requireNoError(t, err)

	// Deferred ModifyInstance sets PendingModifiedValues, NOT PendingMaintenanceActions.
	modInst, err := m.ModifyInstance(ctx, "pmv-db", rdsdriver.ModifyInstanceInput{
		InstanceClass: "db.t3.small",
	})
	requireNoError(t, err)

	if modInst.PendingModifiedValues == nil || modInst.PendingModifiedValues.InstanceClass != "db.t3.small" {
		t.Fatalf("expected PendingModifiedValues.InstanceClass=db.t3.small, got %+v", modInst.PendingModifiedValues)
	}

	// Deferred ModifyCluster sets Cluster.PendingModifiedValues, NOT PendingMaintenanceActions.
	modCl, err := m.ModifyCluster(ctx, "pmv-cl", rdsdriver.ModifyInstanceInput{
		EngineVersion:            "16.1",
		AllowMajorVersionUpgrade: true,
	})
	requireNoError(t, err)

	if modCl.PendingModifiedValues == nil || modCl.PendingModifiedValues.EngineVersion != "16.1" {
		t.Fatalf("expected Cluster.PendingModifiedValues.EngineVersion=16.1, got %+v", modCl.PendingModifiedValues)
	}

	actions, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{})
	requireNoError(t, err)
	assertEqual(t, 0, len(actions))

	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInImmediate,
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("expected NotFound for ApplyPendingMaintenanceAction on modify-deferred instance, got %v", err)
	}

	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: cl.ARN,
		ApplyAction:        maintActionDBUpgrade,
		OptInType:          optInImmediate,
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("expected NotFound for ApplyPendingMaintenanceAction on modify-deferred cluster, got %v", err)
	}

	// Subsequent ModifyInstance with ApplyImmediately=true applies both new and pending changes.
	flushed, err := m.ModifyInstance(ctx, "pmv-db", rdsdriver.ModifyInstanceInput{
		AllocatedStorage: 40,
		ApplyImmediately: true,
	})
	requireNoError(t, err)
	assertEqual(t, "db.t3.small", flushed.InstanceClass)
	assertEqual(t, 40, flushed.AllocatedStorage)

	if flushed.PendingModifiedValues != nil {
		t.Fatalf("expected PendingModifiedValues nil after ApplyImmediately=true, got %+v", flushed.PendingModifiedValues)
	}

	// Deferred cluster EngineVersion still applies at PreferredMaintenanceWindow via Tick.
	fc.Advance(15 * time.Minute) // 05:00 UTC
	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("expected Tick at maintenance window start to apply deferred cluster EngineVersion")
	}

	assertEqual(t, "16.1", describeOne(t, m, "pmv-cl-1").EngineVersion)
}

func TestScheduleMaintenanceActionLifecycle(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:                         "sched-db",
		Engine:                     "mysql",
		InstanceClass:              "db.t3.micro",
		AllocatedStorage:           20,
		PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
	})
	requireNoError(t, err)

	autoAfter := time.Date(2025, 1, 12, 5, 0, 0, 0, time.UTC)
	forced := time.Date(2025, 1, 19, 5, 0, 0, 0, time.UTC)

	// Schedule -> Describe lists it -> Apply immediate removes it.
	requireNoError(t, m.ScheduleMaintenanceAction(
		ctx, inst.ARN, maintActionOSUpgrade, "OS upgrade", autoAfter, forced,
	))

	listed, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: inst.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(listed))
	detail := listed[0].PendingMaintenanceActionDetails[0]
	assertEqual(t, maintActionOSUpgrade, detail.Action)
	assertEqual(t, "OS upgrade", detail.Description)
	assertEqual(t, "", detail.OptInStatus)

	if detail.AutoAppliedAfterDate == nil || !detail.AutoAppliedAfterDate.Equal(autoAfter) {
		t.Fatalf("AutoAppliedAfterDate = %v, want %v", detail.AutoAppliedAfterDate, autoAfter)
	}

	if detail.ForcedApplyDate == nil || !detail.ForcedApplyDate.Equal(forced) {
		t.Fatalf("ForcedApplyDate = %v, want %v", detail.ForcedApplyDate, forced)
	}

	if detail.CurrentApplyDate != nil {
		t.Fatalf("expected nil CurrentApplyDate before opt-in, got %v", detail.CurrentApplyDate)
	}

	applied, err := m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionOSUpgrade,
		OptInType:          optInImmediate,
	})
	requireNoError(t, err)
	assertEqual(t, optInImmediate, applied.PendingMaintenanceActionDetails[0].OptInStatus)

	listed, err = m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: inst.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 0, len(listed))

	// Schedule again -> next-maintenance -> undo-opt-in -> next-maintenance -> Tick at window applies.
	requireNoError(t, m.ScheduleMaintenanceAction(
		ctx, inst.ARN, maintActionSystemUpdate, "System update", autoAfter, time.Time{},
	))

	res, err := m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInNextMaintenance,
	})
	requireNoError(t, err)
	assertEqual(t, optInNextMaintenance, res.PendingMaintenanceActionDetails[0].OptInStatus)

	wantWindow := time.Date(2025, 1, 5, 5, 0, 0, 0, time.UTC)
	if res.PendingMaintenanceActionDetails[0].CurrentApplyDate == nil ||
		!res.PendingMaintenanceActionDetails[0].CurrentApplyDate.Equal(wantWindow) {
		t.Fatalf("CurrentApplyDate = %v, want %v", res.PendingMaintenanceActionDetails[0].CurrentApplyDate, wantWindow)
	}

	undone, err := m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInUndo,
	})
	requireNoError(t, err)
	assertEqual(t, "", undone.PendingMaintenanceActionDetails[0].OptInStatus)

	if undone.PendingMaintenanceActionDetails[0].CurrentApplyDate != nil {
		t.Fatalf("expected nil CurrentApplyDate after undo-opt-in, got %v", undone.PendingMaintenanceActionDetails[0].CurrentApplyDate)
	}

	_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: inst.ARN,
		ApplyAction:        maintActionSystemUpdate,
		OptInType:          optInNextMaintenance,
	})
	requireNoError(t, err)

	fc.Advance(14 * time.Minute) // 04:59 UTC
	if m.Tick(context.Background(), fc.Now()) {
		t.Fatal("expected Tick before maintenance window not to apply action")
	}

	fc.Advance(1 * time.Minute) // 05:00 UTC
	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("expected Tick at maintenance window start to apply action")
	}

	listed, err = m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: inst.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 0, len(listed))

	// Cluster ARN is also accepted.
	cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID:            "sched-cl",
		Engine:        "aurora-postgresql",
		EngineVersion: "15.4",
	})
	requireNoError(t, err)
	requireNoError(t, m.ScheduleMaintenanceAction(
		ctx, cl.ARN, maintActionDBUpgrade, "Cluster upgrade", autoAfter, forced,
	))

	clListed, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: cl.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(clListed))
	assertEqual(t, maintActionDBUpgrade, clListed[0].PendingMaintenanceActionDetails[0].Action)
}

func TestScheduleMaintenanceActionErrorsAndSnapshot(t *testing.T) {
	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	ctx := context.Background()

	inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID:               "snap-maint-db",
		Engine:           "mysql",
		InstanceClass:    "db.t3.micro",
		AllocatedStorage: 20,
	})
	requireNoError(t, err)

	autoAfter := fc.Now().Add(7 * 24 * time.Hour)
	forced := fc.Now().Add(14 * 24 * time.Hour)

	// Empty ARN -> InvalidArgument.
	err = m.ScheduleMaintenanceAction(ctx, "", maintActionSystemUpdate, "desc", autoAfter, forced)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument for empty ARN, got %v", err)
	}

	// Unknown action -> InvalidArgument.
	err = m.ScheduleMaintenanceAction(ctx, inst.ARN, "unknown-action", "desc", autoAfter, forced)
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("want InvalidArgument for unknown action, got %v", err)
	}

	// Unknown ARN -> NotFound.
	err = m.ScheduleMaintenanceAction(
		ctx, "arn:aws:rds:us-east-1:123456789012:db:missing", maintActionSystemUpdate, "desc", autoAfter, forced,
	)
	if !cerrors.IsNotFound(err) {
		t.Fatalf("want NotFound for unknown ARN, got %v", err)
	}

	// Schedule valid action, snapshot, restore into fresh mock, and verify it is preserved.
	requireNoError(t, m.ScheduleMaintenanceAction(
		ctx, inst.ARN, maintActionCACertRotation, "Rotate CA cert", autoAfter, forced,
	))

	snap, err := m.Snapshot(ctx, false)
	requireNoError(t, err)

	m2, _ := maintenanceRig(fc.Now())
	requireNoError(t, m2.Restore(ctx, snap))

	listed, err := m2.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: inst.ARN,
	})
	requireNoError(t, err)
	assertEqual(t, 1, len(listed))
	detail := listed[0].PendingMaintenanceActionDetails[0]
	assertEqual(t, maintActionCACertRotation, detail.Action)
	assertEqual(t, "Rotate CA cert", detail.Description)

	if detail.AutoAppliedAfterDate == nil || !detail.AutoAppliedAfterDate.Equal(autoAfter) {
		t.Fatalf("restored AutoAppliedAfterDate = %v, want %v", detail.AutoAppliedAfterDate, autoAfter)
	}

	if detail.ForcedApplyDate == nil || !detail.ForcedApplyDate.Equal(forced) {
		t.Fatalf("restored ForcedApplyDate = %v, want %v", detail.ForcedApplyDate, forced)
	}
}

func TestReviewRound4Regressions(t *testing.T) {
	t.Run("point1_failed_rename_apply_immediately_changes_nothing", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "db1", Engine: "mysql", InstanceClass: "db.t3.micro", AllocatedStorage: 20, MasterUserPassword: "old",
		})
		requireNoError(t, err)
		_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "existing", Engine: "mysql", InstanceClass: "db.t3.micro", AllocatedStorage: 20,
		})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{InstanceClass: "db.t3.large"})
		requireNoError(t, err)

		evBefore, _, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{SourceType: "db-instance", SourceIdentifier: "db1"})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "db1", rdsdriver.ModifyInstanceInput{
			NewInstanceID:      "existing",
			AllocatedStorage:   50,
			MasterUserPassword: "new",
			ApplyImmediately:   true,
		})
		if !cerrors.IsAlreadyExists(err) {
			t.Fatalf("want AlreadyExists, got %v", err)
		}

		got := describeOne(t, m, "db1")
		assertEqual(t, "db.t3.micro", got.InstanceClass)
		assertEqual(t, 20, got.AllocatedStorage)
		if got.PendingModifiedValues == nil || got.PendingModifiedValues.InstanceClass != "db.t3.large" {
			t.Fatalf("pending values mutated on failed modify: %+v", got.PendingModifiedValues)
		}
		if m.pendingModSchedule[got.ARN] == nil {
			t.Fatal("pendingModSchedule cleared on failed modify")
		}
		assertEqual(t, "old", m.rootPasswords["db1"])

		evAfter, _, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{SourceType: "db-instance", SourceIdentifier: "db1"})
		requireNoError(t, err)
		assertEqual(t, len(evBefore), len(evAfter))
	})

	t.Run("point2_master_password_rotates_immediately", func(t *testing.T) {
		eng := &recordingEngine{host: "127.0.0.1", port: 55432}
		m := New(config.NewOptions(config.WithDatabaseEngine(eng)))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "pg", Engine: "postgres", MasterUsername: "admin", MasterUserPassword: "old",
			InstanceClass: "db.t3.micro",
		})
		requireNoError(t, err)

		out, err := m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{
			MasterUserPassword: "new",
			InstanceClass:      "db.t3.large",
			ApplyImmediately:   false,
		})
		requireNoError(t, err)
		assertEqual(t, "new", m.rootPasswords["pg"])

		last := lastProvision(t, eng, "pg")
		if last.Password != "new" {
			t.Fatalf("expected immediate engine password rotation, got %q", last.Password)
		}
		if out.PendingModifiedValues == nil || out.PendingModifiedValues.MasterUserPassword != "" {
			t.Fatalf("MasterUserPassword should not remain in PendingModifiedValues: %+v", out.PendingModifiedValues)
		}
		assertEqual(t, "db.t3.large", out.PendingModifiedValues.InstanceClass)
	})

	t.Run("point3_backup_retention_nonzero_to_nonzero_applies_now", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "ret-db", Engine: "mysql", BackupRetentionPeriod: 7,
		})
		requireNoError(t, err)

		out, err := m.ModifyInstance(ctx, "ret-db", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod: 14,
			ApplyImmediately:      false,
		})
		requireNoError(t, err)
		assertEqual(t, 14, out.BackupRetentionPeriod)
		if out.PendingModifiedValues != nil {
			t.Fatalf("expected nil PendingModifiedValues for 7->14, got %+v", out.PendingModifiedValues)
		}
		assertEqual(t, 0, len(m.pendingModSchedule))

		// 7 -> 0 with ApplyImmediately=false defers to maintenance window, then applies on Tick.
		ret0, err := m.ModifyInstance(ctx, "ret-db", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod:    0,
			BackupRetentionPeriodSet: true,
			ApplyImmediately:         false,
		})
		requireNoError(t, err)
		assertEqual(t, 14, ret0.BackupRetentionPeriod)
		if ret0.PendingModifiedValues == nil || ret0.PendingModifiedValues.BackupRetentionPeriod == nil ||
			*ret0.PendingModifiedValues.BackupRetentionPeriod != 0 {
			t.Fatalf("expected pending BackupRetentionPeriod=0, got %+v", ret0.PendingModifiedValues)
		}
		assertEqual(t, 1, len(m.pendingModSchedule))

		m.applyDueMaintenance(time.Date(2025, 1, 5, 5, 0, 0, 0, time.UTC))
		assertEqual(t, 0, describeOne(t, m, "ret-db").BackupRetentionPeriod)

		// 0 -> 5 with ApplyImmediately=false defers to maintenance window.
		ret5, err := m.ModifyInstance(ctx, "ret-db", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod: 5,
			ApplyImmediately:      false,
		})
		requireNoError(t, err)
		assertEqual(t, 0, ret5.BackupRetentionPeriod)
		if ret5.PendingModifiedValues == nil || ret5.PendingModifiedValues.BackupRetentionPeriod == nil ||
			*ret5.PendingModifiedValues.BackupRetentionPeriod != 5 {
			t.Fatalf("expected pending BackupRetentionPeriod=5, got %+v", ret5.PendingModifiedValues)
		}
	})

	t.Run("point4_current_window_with_30min_left_schedules_now", func(t *testing.T) {
		// Sun 05:15 UTC inside sun:05:00-sun:06:00 (45m remaining >= 30m).
		m, fc := maintenanceRig(time.Date(2025, 1, 5, 5, 15, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "win-db", Engine: "mysql", InstanceClass: "db.t3.micro",
			PreferredMaintenanceWindow: "sun:05:00-sun:06:00",
		})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "win-db", rdsdriver.ModifyInstanceInput{
			InstanceClass: "db.t3.large",
		})
		requireNoError(t, err)

		if !m.Tick(context.Background(), fc.Now()) {
			t.Fatal("expected Tick inside current window with >=30m left to apply pending change")
		}
		assertEqual(t, "db.t3.large", describeOne(t, m, "win-db").InstanceClass)

		// Move window on an instance that already has a pending modification so it covers now with >=30m left.
		fc.Set(time.Date(2025, 1, 8, 10, 15, 0, 0, time.UTC)) // Wed 10:15 UTC
		_, err = m.ModifyInstance(ctx, "win-db", rdsdriver.ModifyInstanceInput{
			AllocatedStorage: 80,
		})
		requireNoError(t, err)
		_, err = m.ModifyInstance(ctx, "win-db", rdsdriver.ModifyInstanceInput{
			PreferredMaintenanceWindow: "wed:10:00-wed:11:00",
		})
		requireNoError(t, err)

		if !m.Tick(context.Background(), fc.Now()) {
			t.Fatal("expected Tick after moving window to include now with >=30m left to apply")
		}
		assertEqual(t, 80, describeOne(t, m, "win-db").AllocatedStorage)

		// With only 29m left (10:31 in 10:00-11:00), must wait for next week.
		fc.Set(time.Date(2025, 1, 8, 10, 31, 0, 0, time.UTC))
		_, err = m.ModifyInstance(ctx, "win-db", rdsdriver.ModifyInstanceInput{
			AllocatedStorage: 100,
		})
		requireNoError(t, err)
		if m.Tick(context.Background(), fc.Now()) {
			t.Fatal("expected Tick with <30m left in window NOT to apply")
		}
		assertEqual(t, 80, describeOne(t, m, "win-db").AllocatedStorage)

		// Exact 30m boundary and week-wrap: sat:23:30-sun:00:30 at Sun 00:00 UTC applies immediately.
		fc.Set(time.Date(2025, 1, 5, 0, 0, 0, 0, time.UTC))
		_, err = m.ModifyInstance(ctx, "win-db", rdsdriver.ModifyInstanceInput{
			PreferredMaintenanceWindow: "sat:23:30-sun:00:30",
		})
		requireNoError(t, err)
		if !m.Tick(context.Background(), fc.Now()) {
			t.Fatal("expected Tick on week-wrap window with exact 30m left to apply")
		}
		assertEqual(t, 100, describeOne(t, m, "win-db").AllocatedStorage)
	})

	t.Run("point5_undo_opt_in_falls_back_to_forced_apply", func(t *testing.T) {
		m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "forced-db", Engine: "mysql"})
		requireNoError(t, err)

		forced := time.Date(2025, 1, 12, 12, 0, 0, 0, time.UTC)
		requireNoError(t, m.ScheduleMaintenanceAction(
			ctx, inst.ARN, maintActionSystemUpdate, "Forced patch", time.Time{}, forced,
		))

		_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
			ResourceIdentifier: inst.ARN, ApplyAction: maintActionSystemUpdate, OptInType: optInNextMaintenance,
		})
		requireNoError(t, err)

		_, err = m.ApplyPendingMaintenanceAction(ctx, rdsdriver.ApplyPendingMaintenanceActionInput{
			ResourceIdentifier: inst.ARN, ApplyAction: maintActionSystemUpdate, OptInType: optInUndo,
		})
		requireNoError(t, err)

		fc.Set(forced)
		if !m.Tick(context.Background(), fc.Now()) {
			t.Fatal("expected Tick at ForcedApplyDate after undo-opt-in to apply action")
		}
		actions, err := m.DescribePendingMaintenanceActions(ctx, rdsdriver.DescribePendingMaintenanceActionsInput{
			ResourceIdentifier: inst.ARN,
		})
		requireNoError(t, err)
		assertEqual(t, 0, len(actions))
	})

	t.Run("point6_apply_immediately_flush_records_events_once", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "ev-db", Engine: "mysql", InstanceClass: "db.t3.micro", AllocatedStorage: 20,
		})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "ev-db", rdsdriver.ModifyInstanceInput{InstanceClass: "db.t3.large"})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "ev-db", rdsdriver.ModifyInstanceInput{
			AllocatedStorage: 50, ApplyImmediately: true,
		})
		requireNoError(t, err)

		events, _, err := m.DescribeEvents(ctx, rdsdriver.DescribeEventsInput{SourceType: "db-instance", SourceIdentifier: "ev-db"})
		requireNoError(t, err)

		startCount, finishCount := 0, 0
		for _, e := range events {
			if e.Message == "Applying modification to database instance class." {
				startCount++
			}
			if e.Message == "Finished applying modification to DB instance class." {
				finishCount++
			}
		}
		assertEqual(t, 1, startCount)
		assertEqual(t, 1, finishCount)
	})

	t.Run("point8_overlap_rejected_and_lowercase_stored", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "case-db", Engine: "mysql",
			PreferredMaintenanceWindow: "Mon:04:00-Mon:04:30",
			PreferredBackupWindow:      "02:00-02:30",
		})
		requireNoError(t, err)
		assertEqual(t, "mon:04:00-mon:04:30", inst.PreferredMaintenanceWindow)

		// Overlapping on create.
		_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "overlap-db", Engine: "mysql",
			PreferredMaintenanceWindow: "mon:04:00-mon:04:30",
			PreferredBackupWindow:      "04:15-04:45",
		})
		if err == nil {
			t.Fatal("expected overlap error on CreateInstance")
		}

		// Overlapping on modify.
		_, err = m.ModifyInstance(ctx, "case-db", rdsdriver.ModifyInstanceInput{
			PreferredBackupWindow: "04:00-04:30",
		})
		if err == nil {
			t.Fatal("expected overlap error on ModifyInstance")
		}

		// Touching windows (non-overlapping) succeed.
		_, err = m.ModifyInstance(ctx, "case-db", rdsdriver.ModifyInstanceInput{
			PreferredBackupWindow: "04:30-05:00",
		})
		requireNoError(t, err)

		// Midnight-wrapping backup window overlapping Sunday maintenance window rejected.
		_, err = m.ModifyInstance(ctx, "case-db", rdsdriver.ModifyInstanceInput{
			PreferredBackupWindow:      "23:45-00:15",
			PreferredMaintenanceWindow: "Sun:00:00-Sun:00:30",
		})
		if err == nil {
			t.Fatal("expected midnight-wrap overlap error")
		}

		// Invalid backup window duration (<30m) rejected.
		_, err = m.ModifyInstance(ctx, "case-db", rdsdriver.ModifyInstanceInput{
			PreferredBackupWindow: "02:00-02:15",
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("want InvalidArgument for <30m backup window, got %v", err)
		}

		// Cluster lowercase & overlap.
		cl, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
			ID:                         "case-cl",
			Engine:                     "aurora-postgresql",
			PreferredMaintenanceWindow: "Tue:03:00-Tue:03:30",
			PreferredBackupWindow:      "01:00-01:30",
		})
		requireNoError(t, err)
		assertEqual(t, "tue:03:00-tue:03:30", cl.PreferredMaintenanceWindow)

		_, err = m.ModifyCluster(ctx, "case-cl", rdsdriver.ModifyInstanceInput{
			PreferredBackupWindow: "03:15-03:45",
		})
		if err == nil {
			t.Fatal("expected overlap error on ModifyCluster")
		}
	})

	t.Run("point9_restore_rebuilds_missing_pending_mod_schedule", func(t *testing.T) {
		m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "old-snap-db", Engine: "mysql", InstanceClass: "db.t3.micro",
			PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
		})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "old-snap-db", rdsdriver.ModifyInstanceInput{InstanceClass: "db.t3.large"})
		requireNoError(t, err)

		// Simulate an old state file that stored PendingModifiedValues without pendingModSchedule.
		m.mu.Lock()
		m.pendingModSchedule = map[string]*pendingModEntry{}
		m.mu.Unlock()

		raw, err := m.Snapshot(ctx, false)
		requireNoError(t, err)

		m2, fc2 := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
		requireNoError(t, m2.Restore(ctx, raw))

		fc2.Advance(15 * time.Minute) // 05:00 UTC
		if !m2.Tick(context.Background(), fc2.Now()) {
			t.Fatal("expected restored mock to rebuild pendingModSchedule and apply at maintenance window")
		}
		assertEqual(t, "db.t3.large", describeOne(t, m2, "old-snap-db").InstanceClass)
		_ = fc
	})
}

func TestReviewRound5Regressions(t *testing.T) {
	t.Run("point2_aurora_member_window_checks_cluster_backup_window", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		_, err := m.CreateCluster(ctx, rdsdriver.ClusterConfig{
			ID:                         "au-cl",
			Engine:                     "aurora-postgresql",
			PreferredBackupWindow:      "02:00-02:30",
			PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
		})
		requireNoError(t, err)

		_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID:        "au-m1",
			Engine:    "aurora-postgresql",
			ClusterID: "au-cl",
		})
		requireNoError(t, err)

		// mon:07:00-mon:07:30 overlaps the unused instance default 07:00-07:30,
		// NOT the cluster's 02:00-02:30 backup window, so it must succeed.
		_, err = m.ModifyInstance(ctx, "au-m1", rdsdriver.ModifyInstanceInput{
			PreferredMaintenanceWindow: "mon:07:00-mon:07:30",
		})
		requireNoError(t, err)

		// mon:02:00-mon:02:30 overlaps the cluster's 02:00-02:30 backup window,
		// so it must be rejected with ErrInvalidParameterCombination.
		_, err = m.ModifyInstance(ctx, "au-m1", rdsdriver.ModifyInstanceInput{
			PreferredMaintenanceWindow: "mon:02:00-mon:02:30",
		})
		if err == nil || !errors.Is(err, rdsdriver.ErrInvalidParameterCombination) {
			t.Fatalf("expected ErrInvalidParameterCombination overlapping cluster backup window, got %v", err)
		}

		// CreateInstance with ClusterID must also reject overlapping cluster backup window.
		_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID:                         "au-m2",
			Engine:                     "aurora-postgresql",
			ClusterID:                  "au-cl",
			PreferredMaintenanceWindow: "tue:02:15-tue:02:45",
		})
		if err == nil || !errors.Is(err, rdsdriver.ErrInvalidParameterCombination) {
			t.Fatalf("expected ErrInvalidParameterCombination on CreateInstance member overlap, got %v", err)
		}
	})

	t.Run("point3_backup_retention_range_and_read_replica_source", func(t *testing.T) {
		m, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 0, 0, 0, time.UTC))
		ctx := context.Background()

		// CreateInstance bounds: 0 and 35 valid; -1 and 36 rejected with InvalidArgument.
		if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "ret-neg", Engine: "mysql", BackupRetentionPeriod: -1,
		}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("CreateInstance(-1): want InvalidArgument, got %v", err)
		}
		if _, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "ret-36", Engine: "mysql", BackupRetentionPeriod: 36,
		}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("CreateInstance(36): want InvalidArgument, got %v", err)
		}

		_, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{
			ID: "ret-35", Engine: "mysql", BackupRetentionPeriod: 35,
		})
		requireNoError(t, err)

		// ModifyInstance bounds: -1 and 36 rejected; 35 accepted.
		if _, err := m.ModifyInstance(ctx, "ret-35", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod: -1, BackupRetentionPeriodSet: true,
		}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("ModifyInstance(-1): want InvalidArgument, got %v", err)
		}
		if _, err := m.ModifyInstance(ctx, "ret-35", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod: 36, BackupRetentionPeriodSet: true,
		}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("ModifyInstance(36): want InvalidArgument, got %v", err)
		}

		// Source for read replicas cannot set BackupRetentionPeriod=0.
		_, err = m.CreateDBInstanceReadReplica(ctx, rdsdriver.ReadReplicaConfig{
			ID: "ret-rep", SourceInstanceID: "ret-35",
		})
		requireNoError(t, err)

		_, err = m.ModifyInstance(ctx, "ret-35", rdsdriver.ModifyInstanceInput{
			BackupRetentionPeriod: 0, BackupRetentionPeriodSet: true,
		})
		if err == nil || !errors.Is(err, rdsdriver.ErrInvalidParameterCombination) {
			t.Fatalf("ModifyInstance(0) on replica source: want InvalidParameterCombination, got %v", err)
		}
	})
}
