package rds

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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
		ID: "db1", Engine: "postgres", AllocatedStorage: 20, MasterUsername: "admin", MasterUserPassword: "secret-pw",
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

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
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

// TestRestoreKeepsDeferredZeroBackupRetention checks that a deferred
// BackupRetentionPeriod=0 survives a snapshot round trip and applies in the
// maintenance window.
func TestRestoreKeepsDeferredZeroBackupRetention(t *testing.T) {
	ctx := context.Background()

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

	rawNew, err := snapshottest.Take(ctx, mNew, snapshot.Options{})
	requireNoError(t, err)

	mRestored, fcRestored := maintenanceRig(time.Date(2025, 1, 5, 4, 45, 0, 0, time.UTC))
	requireNoError(t, mRestored.Restore(ctx, rawNew))

	beforeTick := describeOne(t, mRestored, "new-ret0")
	if beforeTick.PendingModifiedValues == nil || beforeTick.PendingModifiedValues.BackupRetentionPeriod == nil ||
		*beforeTick.PendingModifiedValues.BackupRetentionPeriod != 0 {
		t.Fatalf("restore must keep the pending BackupRetentionPeriod=0, got %+v",
			beforeTick.PendingModifiedValues)
	}

	fcRestored.Advance(20 * time.Minute)
	if !mRestored.Tick(context.Background(), fcRestored.Now()) {
		t.Fatal("expected Tick to apply genuine deferred BackupRetentionPeriod=0")
	}
	assertEqual(t, 0, describeOne(t, mRestored, "new-ret0").BackupRetentionPeriod)
}

// TestSnapshotKeepsLogExportsAndTagCopy checks the log exports and the tag copy
// setting survive a restore, and that a snapshot taken after it still gets the
// instance's tags.
func TestSnapshotKeepsLogExportsAndTagCopy(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db", Engine: "mysql", MasterUsername: "admin",
		CopyTagsToSnapshot: true, EnabledLogExports: []string{"error", "general"},
		Tags: map[string]string{"env": "prod", "team": "a"},
	}); err != nil {
		t.Fatalf("create instance: %v", err)
	}

	if _, err := src.ModifyInstance(ctx, "db", rdsdriver.ModifyInstanceInput{
		EnableLogExports: []string{"slowquery"}, DisableLogExports: []string{"general"},
	}); err != nil {
		t.Fatalf("modify instance: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.DescribeInstances(ctx, []string{"db"})
	if err != nil || len(got) != 1 {
		t.Fatalf("describe = %+v, %v", got, err)
	}

	if !got[0].CopyTagsToSnapshot || !slices.Equal(got[0].EnabledLogExports, []string{"error", "slowquery"}) {
		t.Fatalf("copy tags = %v, log exports = %v", got[0].CopyTagsToSnapshot, got[0].EnabledLogExports)
	}

	snap, err := dst.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{ID: "s", InstanceID: "db", Tags: map[string]string{"team": "b"}})
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}

	if want := map[string]string{"env": "prod", "team": "b"}; !maps.Equal(snap.Tags, want) {
		t.Fatalf("snapshot tags = %v, want %v", snap.Tags, want)
	}
}

// TestSnapshotDuringTagWrites checks a snapshot does not read the tags
// while another call changes them. It fails under -race otherwise.
func TestSnapshotDuringTagWrites(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	group, err := m.CreateDBSubnetGroup(ctx, rdsdriver.SubnetGroupConfig{Name: "sng", Description: "d", SubnetIDs: []string{"subnet-1"}})
	if err != nil {
		t.Fatalf("create subnet group: %v", err)
	}

	stop, done := make(chan struct{}), make(chan error, 1)

	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}

			if err := m.AddTagsToResource(ctx, group.ARN, map[string]string{"n": strconv.Itoa(i)}); err != nil {
				done <- err
				return
			}
		}
	}()

	for range 200 {
		if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
	}

	close(stop)

	if err := <-done; err != nil {
		t.Fatalf("write: %v", err)
	}
}
