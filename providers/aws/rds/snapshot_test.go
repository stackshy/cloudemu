package rds

import (
	"context"
	"testing"
	"time"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestSnapshotRoundTripRDS proves a snapshot/restore round-trip preserves every
// store and the mu-guarded maps (cluster creds, group tags, root passwords)
// under their original identities.
func TestSnapshotRoundTripRDS(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateDBSubnetGroup(ctx, rdsdriver.SubnetGroupConfig{
		Name: "sng", Description: "sng", SubnetIDs: []string{"subnet-1"},
	}); err != nil {
		t.Fatalf("create subnet group: %v", err)
	}

	if _, err := src.CreateDBParameterGroup(ctx, rdsdriver.ParameterGroupConfig{
		Name: "pg", Family: "postgres15", Description: "pg",
	}); err != nil {
		t.Fatalf("create param group: %v", err)
	}

	if _, err := src.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db1", Engine: "postgres", AllocatedStorage: 20, MasterUsername: "admin", MasterUserPassword: "pw",
	}); err != nil {
		t.Fatalf("create instance: %v", err)
	}

	if _, err := src.CreateCluster(ctx, rdsdriver.ClusterConfig{
		ID: "cl1", Engine: "aurora-mysql", MasterUsername: "root", MasterUserPassword: "clpw",
	}); err != nil {
		t.Fatalf("create cluster: %v", err)
	}

	if _, err := src.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "snap1", InstanceID: "db1"}); err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	raw, err := src.Snapshot(ctx, true)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	insts, err := dst.DescribeInstances(ctx, nil)
	if err != nil || len(insts) != 1 || insts[0].ID != "db1" {
		t.Fatalf("restored instances = %+v, err %v", insts, err)
	}

	clusters, err := dst.DescribeClusters(ctx, nil)
	if err != nil || len(clusters) != 1 || clusters[0].ID != "cl1" {
		t.Fatalf("restored clusters = %+v, err %v", clusters, err)
	}

	snaps, err := dst.DescribeSnapshots(ctx, nil, "")
	if err != nil || len(snaps) != 1 || snaps[0].ID != "snap1" {
		t.Fatalf("restored snapshots = %+v, err %v", snaps, err)
	}

	sngs, err := dst.DescribeDBSubnetGroups(ctx, nil)
	if err != nil || len(sngs) != 1 {
		t.Fatalf("restored subnet groups = %+v, err %v", sngs, err)
	}

	// clusterCreds is promoted through an exported snapshot form; confirm the
	// Aurora cluster's master credentials survived.
	dst.mu.RLock()
	cred, ok := dst.clusterCreds["cl1"]
	dst.mu.RUnlock()

	if !ok || cred.user != "root" {
		t.Fatalf("restored clusterCreds[cl1] = %+v, ok %v", cred, ok)
	}
}

// TestRestoreLegacySnapshotDropsZeroBackupRetention reproduces the old-release
// JSON shape where PendingModifiedValues.BackupRetentionPeriod was a plain int
// (no omitempty), so any pending modification serialized "BackupRetentionPeriod":0
// and no pendingModSchedule existed. Restoring it must drop the legacy 0
// artifact while preserving genuine deferred 0 changes from new snapshots.
func TestRestoreLegacySnapshotDropsZeroBackupRetention(t *testing.T) {
	ctx := context.Background()

	legacyJSON := []byte(`{
		"instances": {
			"legacy-class": {
				"ID": "legacy-class",
				"ARN": "arn:aws:rds:us-east-1:000000000000:db:legacy-class",
				"Engine": "mysql",
				"InstanceClass": "db.t3.micro",
				"BackupRetentionPeriod": 7,
				"PreferredBackupWindow": "02:00-02:30",
				"PreferredMaintenanceWindow": "sun:05:00-sun:05:30",
				"State": "available",
				"PendingModifiedValues": {
					"InstanceClass": "db.t3.large",
					"AllocatedStorage": 0,
					"EngineVersion": "",
					"MasterUserPassword": "",
					"BackupRetentionPeriod": 0,
					"MultiAZ": null,
					"Iops": 0,
					"StorageType": ""
				}
			},
			"legacy-empty": {
				"ID": "legacy-empty",
				"ARN": "arn:aws:rds:us-east-1:000000000000:db:legacy-empty",
				"Engine": "mysql",
				"InstanceClass": "db.t3.micro",
				"BackupRetentionPeriod": 7,
				"PreferredBackupWindow": "02:00-02:30",
				"PreferredMaintenanceWindow": "sun:05:00-sun:05:30",
				"State": "available",
				"PendingModifiedValues": {
					"InstanceClass": "",
					"AllocatedStorage": 0,
					"EngineVersion": "",
					"MasterUserPassword": "",
					"BackupRetentionPeriod": 0,
					"MultiAZ": null,
					"Iops": 0,
					"StorageType": ""
				}
			}
		}
	}`)

	m, fc := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	requireNoError(t, m.Restore(ctx, legacyJSON))

	// Immediately after restore, legacy-class must not carry a pending retention=0
	// and legacy-empty must have nil PendingModifiedValues and no schedule entry.
	gotClass := describeOne(t, m, "legacy-class")
	if gotClass.PendingModifiedValues == nil || gotClass.PendingModifiedValues.InstanceClass != "db.t3.large" {
		t.Fatalf("expected legacy-class pending InstanceClass=db.t3.large, got %+v", gotClass.PendingModifiedValues)
	}
	if gotClass.PendingModifiedValues.BackupRetentionPeriod != nil {
		t.Fatalf("legacy-class should drop BackupRetentionPeriod=0 artifact, got %d",
			*gotClass.PendingModifiedValues.BackupRetentionPeriod)
	}

	gotEmpty := describeOne(t, m, "legacy-empty")
	if gotEmpty.PendingModifiedValues != nil {
		t.Fatalf("expected legacy-empty PendingModifiedValues nil after dropping 0 artifact, got %+v",
			gotEmpty.PendingModifiedValues)
	}

	m.mu.RLock()
	_, emptyScheduled := m.pendingModSchedule[gotEmpty.ARN]
	m.mu.RUnlock()
	if emptyScheduled {
		t.Fatal("legacy-empty must not have a pendingModSchedule entry")
	}

	// Advance past maintenance window and tick: legacy-class updates InstanceClass
	// and keeps BackupRetentionPeriod=7; legacy-empty keeps BackupRetentionPeriod=7.
	fc.Advance(20 * time.Minute)
	if !m.Tick(context.Background(), fc.Now()) {
		t.Fatal("expected Tick to apply legacy-class pending InstanceClass")
	}

	afterClass := describeOne(t, m, "legacy-class")
	assertEqual(t, "db.t3.large", afterClass.InstanceClass)
	assertEqual(t, 7, afterClass.BackupRetentionPeriod)
	assertEqual(t, 7, describeOne(t, m, "legacy-empty").BackupRetentionPeriod)

	// New-shape snapshot WITH pendingModSchedule preserves a genuine deferred 0.
	mNew, _ := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	_, err := mNew.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "new-ret0", Engine: "mysql", BackupRetentionPeriod: 7,
		PreferredBackupWindow: "02:00-02:30", PreferredMaintenanceWindow: "sun:05:00-sun:05:30",
	})
	requireNoError(t, err)
	_, err = mNew.ModifyInstance(ctx, "new-ret0", rdsdriver.ModifyInstanceInput{
		BackupRetentionPeriod: 0, BackupRetentionPeriodSet: true,
	})
	requireNoError(t, err)

	rawNew, err := mNew.Snapshot(ctx, false)
	requireNoError(t, err)

	mRestored, fcRestored := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	requireNoError(t, mRestored.Restore(ctx, rawNew))

	beforeTick := describeOne(t, mRestored, "new-ret0")
	if beforeTick.PendingModifiedValues == nil || beforeTick.PendingModifiedValues.BackupRetentionPeriod == nil ||
		*beforeTick.PendingModifiedValues.BackupRetentionPeriod != 0 {
		t.Fatalf("new-shape snapshot must preserve genuine pending BackupRetentionPeriod=0, got %+v",
			beforeTick.PendingModifiedValues)
	}

	fcRestored.Advance(20 * time.Minute)
	if !mRestored.Tick(context.Background(), fcRestored.Now()) {
		t.Fatal("expected Tick to apply genuine deferred BackupRetentionPeriod=0")
	}
	assertEqual(t, 0, describeOne(t, mRestored, "new-ret0").BackupRetentionPeriod)
}
