package redshift

import (
	"context"
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestMasterPasswordRules(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for _, pw := range []string{"Short1", "alllower1", "ALLUPPER1", "NoDigitsHere", "Has space1", `Quote"1aaaa`, "Slash/1aaaa", "At@1aaaaaa", "Ünicode1aa"} {
		_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", MasterUserPassword: pw})
		if err == nil {
			t.Fatalf("password %q was accepted", pw)
		}
	}

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", MasterUserPassword: "Passw0rd"})
	requireNoError(t, err)
	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{MasterUserPassword: "weak", NodeType: "ra3.large"})
	assertError(t, err, true)

	got, err := m.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)
	assertEqual(t, "", got[0].NodeType)
}

func TestModifyClusterKmsKey(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{KmsKeyID: "k1"})
	if !errors.Is(err, rdbdriver.ErrInvalidParameterCombination) {
		t.Fatalf("key on an unencrypted cluster: err = %v", err)
	}

	for _, step := range []struct {
		in        rdbdriver.ModifyInstanceInput
		encrypted bool
		key       string
	}{
		{rdbdriver.ModifyInstanceInput{Encrypted: ptr(true), KmsKeyID: "k1"}, true, "k1"},
		{rdbdriver.ModifyInstanceInput{KmsKeyID: "k2"}, true, "k2"},
		{rdbdriver.ModifyInstanceInput{Port: 5440}, true, "k2"},
		{rdbdriver.ModifyInstanceInput{Encrypted: ptr(false)}, false, ""},
		{rdbdriver.ModifyInstanceInput{Encrypted: ptr(true)}, true, "alias/aws/redshift"},
	} {
		got, err := m.ModifyCluster(ctx, "c1", step.in)
		requireNoError(t, err)
		assertEqual(t, step.encrypted, got.Encrypted)
		assertEqual(t, step.key, got.KmsKeyID)
	}
}

func TestClusterManualSnapshotRetention(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	assertEqual(t, -1, c.ManualSnapshotRetentionPeriod)

	c, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{ManualSnapshotRetentionPeriod: ptr(7)})
	requireNoError(t, err)
	assertEqual(t, 7, c.ManualSnapshotRetentionPeriod)

	// A snapshot takes the cluster's period unless it has its own.
	s, err := m.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{ID: "s1", ClusterID: "c1"})
	requireNoError(t, err)
	assertEqual(t, 7, s.ManualSnapshotRetentionPeriod)

	s, err = m.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{
		ID: "s2", ClusterID: "c1", ManualSnapshotRetentionPeriod: ptr(-1),
	})
	requireNoError(t, err)
	assertEqual(t, -1, s.ManualSnapshotRetentionPeriod)

	for _, bad := range []int{0, -2, 3654} {
		_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{ManualSnapshotRetentionPeriod: ptr(bad)})
		assertError(t, err, true)
		_, err = m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c2", ManualSnapshotRetentionPeriod: ptr(bad)})
		assertError(t, err, true)
	}
}

func TestRestoreClusterOverrides(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{
		ID: "src", NodeType: "ra3.xlplus", NumberOfNodes: 2, Port: 5440, DatabaseName: "app",
		AutomatedSnapshotRetentionPeriod: 9, PreferredMaintenanceWindow: "sun:01:00-sun:01:30",
	})
	requireNoError(t, err)
	snap, err := m.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{ID: "s1", ClusterID: "src"})
	requireNoError(t, err)

	// No overrides: the source settings carry over. The snapshot can be named by ARN.
	c, err := m.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{NewClusterID: "plain", SnapshotID: snap.ARN})
	requireNoError(t, err)
	assertEqual(t, 5440, c.Port)
	assertEqual(t, 9, c.AutomatedSnapshotRetentionPeriod)
	assertEqual(t, "sun:01:00-sun:01:30", c.PreferredMaintenanceWindow)
	assertEqual(t, "app", c.DatabaseName)
	assertEqual(t, 2, c.NumberOfNodes)
	assertEqual(t, true, c.AllowVersionUpgrade)

	_, err = m.CreateClusterParameterGroup(ctx, "pg", "redshift-1.0", "d", nil)
	requireNoError(t, err)

	c, err = m.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{
		NewClusterID: "custom", SnapshotID: "s1", KmsKeyID: "k1",
		Redshift: &rdbdriver.RedshiftRestoreOptions{
			NodeType: "ra3.4xlarge", NumberOfNodes: 4, Port: 5450, Encrypted: true, PubliclyAccessible: true,
			ParameterGroupName: "pg", VPCSecurityGroups: []string{"sg-1"}, AllowVersionUpgrade: ptr(false),
			AutomatedSnapshotRetentionPeriod: ptr(0), ManualSnapshotRetentionPeriod: ptr(3),
		},
	})
	requireNoError(t, err)
	assertEqual(t, "ra3.4xlarge", c.NodeType)
	assertEqual(t, 4, c.NumberOfNodes)
	assertEqual(t, 5450, c.Port)
	assertEqual(t, "k1", c.KmsKeyID)
	assertEqual(t, true, c.Encrypted)
	assertEqual(t, true, c.PubliclyAccessible)
	assertEqual(t, "pg", c.DBClusterParameterGroupName)
	assertEqual(t, "sg-1", c.VPCSecurityGroups[0])
	assertEqual(t, false, c.AllowVersionUpgrade)
	assertEqual(t, 0, c.AutomatedSnapshotRetentionPeriod)
	assertEqual(t, 3, c.ManualSnapshotRetentionPeriod)
	assertEqual(t, "2008 3003", eventIDs(t, m, "cluster", "custom"))

	for _, o := range []rdbdriver.RedshiftRestoreOptions{
		{ParameterGroupName: "nope"}, {SubnetGroupName: "nope"}, {ClusterSecurityGroups: []string{"nope"}},
		{Port: 80}, {NumberOfNodes: -1}, {ManualSnapshotRetentionPeriod: ptr(0)},
	} {
		_, err = m.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{NewClusterID: "bad", SnapshotID: "s1", Redshift: &o})
		if err == nil {
			t.Fatalf("restore with %+v was accepted", o)
		}
	}

	_, err = m.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{
		NewClusterID: "bad", SnapshotID: "arn:aws:redshift:us-east-1:123456789012:snapshot:other/s1",
	})
	assertError(t, err, true)
	assertEqual(t, false, m.clusters.Has("bad"))
}

func TestDeleteWithFinalSnapshotFailures(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	assertError(t, m.DeleteClusterWithFinalSnapshot(ctx, "nope", "f", nil), true)

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	assertError(t, m.DeleteClusterWithFinalSnapshot(ctx, "c1", "f", ptr(0)), true)
	assertEqual(t, true, m.clusters.Has("c1"))
	assertEqual(t, false, m.clusterSnapshots.Has("f"))

	requireNoError(t, m.DeleteClusterWithFinalSnapshot(ctx, "c1", "f", ptr(5)))

	s, _ := m.clusterSnapshots.Get("f")
	assertEqual(t, 5, s.ManualSnapshotRetentionPeriod)
}

func TestResizeCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus", NumberOfNodes: 2})
	requireNoError(t, err)

	c, err := m.ResizeCluster(ctx, ResizeClusterInput{ClusterID: "c1", NumberOfNodes: 4})
	requireNoError(t, err)
	assertEqual(t, 4, c.NumberOfNodes)
	assertEqual(t, "ra3.xlplus", c.NodeType)

	c, err = m.ResizeCluster(ctx, ResizeClusterInput{ClusterID: "c1", NodeType: "ra3.large", Classic: ptr(true)})
	requireNoError(t, err)
	assertEqual(t, "ra3.large", c.NodeType)
	assertEqual(t, "2000 3011 3534 2006 3002", eventIDs(t, m, "cluster", "c1"))

	for _, in := range []ResizeClusterInput{
		{}, {ClusterID: "c1"}, {ClusterID: "nope", NumberOfNodes: 2}, {ClusterID: "c1", NumberOfNodes: -1},
		{ClusterID: "c1", ClusterType: "huge"}, {ClusterID: "c1", ClusterType: "single-node", NumberOfNodes: 2},
	} {
		_, err = m.ResizeCluster(ctx, in)
		assertError(t, err, true)
	}
}

func TestReservedNodes(t *testing.T) {
	m, fc := newAsyncMock()
	ctx := context.Background()

	offerings, err := m.DescribeReservedNodeOfferings(ctx, "")
	requireNoError(t, err)

	node, err := m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, 3)
	requireNoError(t, err)
	assertEqual(t, "active", node.State)
	assertEqual(t, 3, node.NodeCount)

	fc.Advance(366 * 24 * 60 * 60 * 1e9)

	nodes, err := m.DescribeReservedNodes(ctx, node.ID)
	requireNoError(t, err)
	assertEqual(t, "retired", nodes[0].State)

	_, err = m.DescribeReservedNodes(ctx, "nope")
	requireFault(t, err, "ReservedNodeNotFound")
	_, err = m.PurchaseReservedNodeOffering(ctx, "nope", 1)
	requireFault(t, err, "ReservedNodeOfferingNotFound")
	_, err = m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, 0)
	assertError(t, err, true)
}

func TestClusterCatalog(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	v, err := m.DescribeClusterVersions(ctx, "", "redshift-1.0")
	requireNoError(t, err)
	assertEqual(t, "1.0", v[0].Version)
	v, err = m.DescribeClusterVersions(ctx, "9.9", "")
	requireNoError(t, err)
	assertEqual(t, 0, len(v))

	o, err := m.DescribeOrderableClusterOptions(ctx, "", "ra3.large")
	requireNoError(t, err)
	assertEqual(t, 2, len(o))
	assertEqual(t, "us-east-1a", o[0].AvailabilityZones[0])
}

func TestDescribeTaggedResources(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", Tags: map[string]string{"env": "dev", "team": "a"}})
	requireNoError(t, err)
	s, err := m.CreateClusterSnapshot(ctx, rdbdriver.ClusterSnapshotConfig{ID: "s1", ClusterID: "c1", Tags: map[string]string{"env": "prod"}})
	requireNoError(t, err)
	assertEqual(t, "arn:aws:redshift:us-east-1:123456789012:snapshot:c1/s1", s.ARN)

	for _, tc := range []struct {
		f    TagFilter
		want int
	}{
		{TagFilter{}, 3},
		{TagFilter{ResourceName: c.ARN}, 2},
		{TagFilter{ResourceName: s.ARN}, 1},
		{TagFilter{ResourceType: "Cluster"}, 2},
		{TagFilter{ResourceType: "snapshot"}, 1},
		{TagFilter{ResourceType: "hsm certificate"}, 0},
		{TagFilter{Keys: []string{"env"}}, 2},
		{TagFilter{Keys: []string{"env"}, Values: []string{"prod", "x"}}, 1},
	} {
		got, err := m.DescribeTaggedResources(ctx, &tc.f)
		requireNoError(t, err)
		assertEqual(t, tc.want, len(got))
	}

	for _, f := range []TagFilter{
		{ResourceType: "bogus"}, {ResourceType: "cluster", ResourceName: c.ARN}, {ResourceName: c.ARN + "x"},
		{ResourceName: "arn:aws:redshift:us-east-1:123456789012:snapshot:other/s1"},
	} {
		_, err := m.DescribeTaggedResources(ctx, &f)
		assertError(t, err, true)
	}
}

// Every store added after the first release survives a save and load, and a
// file written before them loads with their starting state.
func TestSnapshotNewStoresAndOldFiles(t *testing.T) {
	src := newTestMock()
	ctx := context.Background()

	c, err := src.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", ManualSnapshotRetentionPeriod: ptr(4)})
	requireNoError(t, err)
	_, err = src.EnableLogging(ctx, "c1", &LoggingStatus{BucketName: "logs"})
	requireNoError(t, err)
	_, err = src.CreateClusterSecurityGroup(ctx, "sg", "d", nil)
	requireNoError(t, err)
	_, err = src.CreateScheduledAction(ctx, "a", ScheduledActionInput{
		Schedule: ptr("cron(0 10 * * ? *)"), IAMRole: ptr(testRole),
		Target: &TargetAction{Type: TargetResizeCluster, ClusterID: "c1", Resize: &ResizeClusterInput{NumberOfNodes: 2}},
	})
	requireNoError(t, err)
	_, err = src.PurchaseReservedNodeOffering(ctx, reservedNodeOfferings()[0].ID, 1)
	requireNoError(t, err)

	raw, err := src.Snapshot(ctx, true)
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, raw))

	logging, err := dst.DescribeLoggingStatus(ctx, "c1")
	requireNoError(t, err)
	assertEqual(t, "logs", logging.BucketName)

	got, err := dst.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)
	assertEqual(t, 4, got[0].ManualSnapshotRetentionPeriod)

	actions, err := dst.DescribeScheduledActions(ctx, ScheduledActionFilter{})
	requireNoError(t, err)
	assertEqual(t, 2, actions[0].Target.Resize.NumberOfNodes)
	assertEqual(t, true, dst.securityGroups.Has("sg"))
	assertEqual(t, 1, len(dst.reservedNodes.All()))
	assertEqual(t, "2000", eventIDs(t, dst, "cluster", "c1"))

	// The old format: short snapshot ARNs, stopped clusters, no new stores.
	const oldARN = "arn:aws:redshift:us-east-1:123456789012:snapshot:s1"

	clusters := memstore.New[rdbdriver.Cluster]()
	clusters.Set("old", rdbdriver.Cluster{ID: "old", ARN: c.ARN, State: "stopped"})
	snaps := memstore.New[rdbdriver.ClusterSnapshot]()
	snaps.Set("s1", rdbdriver.ClusterSnapshot{ID: "s1", ClusterID: "old", ARN: oldARN})

	rawClusters, err := clusters.Snapshot()
	requireNoError(t, err)
	rawSnaps, err := snaps.Snapshot()
	requireNoError(t, err)

	old := `{"clusters":` + string(rawClusters) + `,"clusterSnapshots":` + string(rawSnaps) + `,"tagsByArn":{"` + oldARN + `":{"k":"v"}}}`
	requireNoError(t, dst.Restore(ctx, []byte(old)))

	assertEqual(t, "paused", clusterState(t, dst, "old"))
	requireNoError(t, dst.StartCluster(ctx, "old"))

	list, err := dst.DescribeClusterSnapshots(ctx, []string{"s1"}, "")
	requireNoError(t, err)
	assertEqual(t, "arn:aws:redshift:us-east-1:123456789012:snapshot:old/s1", list[0].ARN)
	assertEqual(t, "v", list[0].Tags["k"])

	// Restoring a snapshot with no captured settings uses the defaults.
	restored, err := dst.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{NewClusterID: "n", SnapshotID: "s1"})
	requireNoError(t, err)
	assertEqual(t, 5439, restored.Port)
	assertEqual(t, 1, restored.AutomatedSnapshotRetentionPeriod)

	assertEqual(t, 0, len(dst.logging.All()))
	assertEqual(t, 0, len(dst.scheduledActions.All()))
	assertEqual(t, 0, len(dst.reservedNodes.All()))
	assertEqual(t, false, dst.securityGroups.Has("sg"))
	assertEqual(t, true, dst.securityGroups.Has("default"))

	// A file with no tags at all must still leave a usable tag store.
	requireNoError(t, dst.Restore(ctx, []byte(`{}`)))
	_, err = dst.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c9", Tags: map[string]string{"k": "v"}})
	requireNoError(t, err)
}
