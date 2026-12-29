package redshift

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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

	// Exactly one of the identifier and the ARN names the snapshot.
	arnOnly := &rdbdriver.RedshiftRestoreOptions{SnapshotARN: snap.ARN}
	for _, in := range []rdbdriver.RestoreClusterInput{
		{NewClusterID: "bad"}, {NewClusterID: "bad", SnapshotID: "s1", Redshift: arnOnly},
	} {
		_, err = m.RestoreClusterFromSnapshot(ctx, in)
		assertEqual(t, true, errors.Is(err, rdbdriver.ErrInvalidParameterCombination))
	}

	assertEqual(t, false, m.clusters.Has("bad"))

	_, err = m.RestoreClusterFromSnapshot(ctx, rdbdriver.RestoreClusterInput{NewClusterID: "by-arn", Redshift: arnOnly})
	requireNoError(t, err)
}

func TestDeleteWithFinalSnapshotFailures(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	assertError(t, m.DeleteClusterWithSnapshot(ctx, "nope", rdbdriver.FinalSnapshot{ID: "f"}), true)

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)
	assertError(t, m.DeleteClusterWithSnapshot(ctx, "c1", rdbdriver.FinalSnapshot{ID: "f", RetentionPeriod: ptr(0)}), true)
	assertEqual(t, true, m.clusters.Has("c1"))
	assertEqual(t, false, m.clusterSnapshots.Has("f"))

	requireNoError(t, m.DeleteClusterWithSnapshot(ctx, "c1", rdbdriver.FinalSnapshot{ID: "f", RetentionPeriod: ptr(5)}))

	s, _ := m.clusterSnapshots.Get("f")
	assertEqual(t, 5, s.ManualSnapshotRetentionPeriod)
}

func TestResizeCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", NodeType: "ra3.xlplus", NumberOfNodes: 2})
	requireNoError(t, err)

	c, err := m.ResizeCluster(ctx, rdbdriver.RedshiftResizeInput{ClusterID: "c1", NumberOfNodes: 4})
	requireNoError(t, err)
	assertEqual(t, 4, c.NumberOfNodes)
	assertEqual(t, "ra3.xlplus", c.NodeType)

	c, err = m.ResizeCluster(ctx, rdbdriver.RedshiftResizeInput{ClusterID: "c1", NodeType: "ra3.large", Classic: ptr(true)})
	requireNoError(t, err)
	assertEqual(t, "ra3.large", c.NodeType)
	assertEqual(t, "2000 3011 3534 2006 3002", eventIDs(t, m, "cluster", "c1"))

	for _, in := range []rdbdriver.RedshiftResizeInput{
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

	node, err := m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, ptr(3))
	requireNoError(t, err)
	assertEqual(t, "active", node.State)
	assertEqual(t, 3, node.NodeCount)

	single, err := m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, nil)
	requireNoError(t, err)
	assertEqual(t, 1, single.NodeCount)

	fc.Advance(366 * 24 * 60 * 60 * 1e9)

	nodes, err := m.DescribeReservedNodes(ctx, node.ID)
	requireNoError(t, err)
	assertEqual(t, "retired", nodes[0].State)

	_, err = m.DescribeReservedNodes(ctx, "nope")
	requireFault(t, err, "ReservedNodeNotFound")
	_, err = m.PurchaseReservedNodeOffering(ctx, "nope", ptr(1))
	requireFault(t, err, "ReservedNodeOfferingNotFound")
	_, err = m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, ptr(0))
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
		f    rdbdriver.RedshiftTagFilter
		want int
	}{
		{rdbdriver.RedshiftTagFilter{}, 3},
		{rdbdriver.RedshiftTagFilter{ResourceName: c.ARN}, 2},
		{rdbdriver.RedshiftTagFilter{ResourceName: s.ARN}, 1},
		{rdbdriver.RedshiftTagFilter{ResourceType: "Cluster"}, 2},
		{rdbdriver.RedshiftTagFilter{ResourceType: "snapshot"}, 1},
		{rdbdriver.RedshiftTagFilter{ResourceType: "hsm certificate"}, 0},
		{rdbdriver.RedshiftTagFilter{Keys: []string{"env"}}, 2},
		{rdbdriver.RedshiftTagFilter{Keys: []string{"env"}, Values: []string{"prod", "x"}}, 1},
	} {
		got, err := m.DescribeTaggedResources(ctx, &tc.f)
		requireNoError(t, err)
		assertEqual(t, tc.want, len(got))
	}

	for _, f := range []rdbdriver.RedshiftTagFilter{
		{ResourceType: "bogus"}, {ResourceType: "cluster", ResourceName: c.ARN}, {ResourceName: c.ARN + "x"},
		{ResourceName: "arn:aws:redshift:us-east-1:123456789012:snapshot:other/s1"},
	} {
		_, err := m.DescribeTaggedResources(ctx, &f)
		assertError(t, err, true)
	}
}

// The clusters' side stores survive a save and load.
func TestSnapshotSideStores(t *testing.T) {
	src := newTestMock()
	ctx := context.Background()

	_, err := src.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1", ManualSnapshotRetentionPeriod: ptr(4)})
	requireNoError(t, err)
	_, err = src.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs"})
	requireNoError(t, err)
	_, err = src.CreateClusterSecurityGroup(ctx, "sg", "d", nil)
	requireNoError(t, err)
	_, err = src.CreateScheduledAction(ctx, "a", rdbdriver.RedshiftScheduledActionInput{
		Schedule: ptr("cron(0 10 * * ? *)"), IAMRole: ptr(testRole),
		Targets: []rdbdriver.RedshiftTargetAction{{Type: rdbdriver.RedshiftTargetResizeCluster, ClusterID: "c1", Resize: &rdbdriver.RedshiftResizeInput{NumberOfNodes: 2}}},
	})
	requireNoError(t, err)
	_, err = src.PurchaseReservedNodeOffering(ctx, reservedNodeOfferings()[0].ID, ptr(1))
	requireNoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := newTestMock()
	requireNoError(t, dst.Restore(ctx, raw))

	logging, err := dst.DescribeLoggingStatus(ctx, "c1")
	requireNoError(t, err)
	assertEqual(t, "logs", logging.BucketName)

	got, err := dst.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)
	assertEqual(t, 4, got[0].ManualSnapshotRetentionPeriod)

	actions, err := dst.DescribeScheduledActions(ctx, rdbdriver.RedshiftScheduledActionFilter{})
	requireNoError(t, err)
	assertEqual(t, 2, actions[0].Target.Resize.NumberOfNodes)
	assertEqual(t, true, dst.securityGroups.Has("sg"))
	assertEqual(t, 1, len(dst.reservedNodes.All()))
	assertEqual(t, "2000", eventIDs(t, dst, "cluster", "c1"))

	// Restoring an empty state replaces everything, and leaves a usable tag store.
	empty, err := snapshottest.Take(ctx, newTestMock(), snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)
	requireNoError(t, dst.Restore(ctx, empty))

	assertEqual(t, 0, len(dst.logging.All()))
	assertEqual(t, 0, len(dst.scheduledActions.All()))
	assertEqual(t, 0, len(dst.reservedNodes.All()))
	assertEqual(t, false, dst.securityGroups.Has("sg"))
	assertEqual(t, true, dst.securityGroups.Has("default"))

	_, err = dst.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c9", Tags: map[string]string{"k": "v"}})
	requireNoError(t, err)
}

// A notification still waiting for its time is delivered after a restore.
func TestSnapshotKeepsPendingNotifications(t *testing.T) {
	ctx := context.Background()
	src, clock := newAsyncMock()

	_, err := src.CreateEventSubscription(ctx, rdbdriver.RedshiftEventSubscriptionConfig{
		Name: "sub", SnsTopicARN: "arn:aws:sns:us-east-1:123456789012:t", SourceType: "cluster",
	})
	requireNoError(t, err)
	_, err = src.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	dst := New(src.opts)
	sns := &fakeSNS{}
	dst.SetSNSPublisher(sns)
	requireNoError(t, dst.Restore(ctx, raw))

	dst.Tick(ctx, clock.Now())
	assertEqual(t, 0, len(sns.got))

	clock.Advance(settle.DefaultClusterSettle)
	dst.Tick(ctx, clock.Now())
	assertEqual(t, 1, len(sns.got))
}

// TestOfferingTexts pins that a Go caller gets the same offering and platform
// texts as the server.
func TestOfferingTexts(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	offerings, err := m.DescribeReservedNodeOfferings(ctx, "")
	requireNoError(t, err)

	for i := range offerings {
		o := &offerings[i]
		assertEqual(t, "Regular", o.ReservedNodeOfferingType)
		assertEqual(t, "USD", o.CurrencyCode)

		if o.OfferingType == offeringAllUpfront {
			assertEqual(t, 0, len(o.RecurringCharges))
			continue
		}

		assertEqual(t, 1, len(o.RecurringCharges))
		assertEqual(t, "Hourly", o.RecurringCharges[0].Frequency)
		assertEqual(t, true, o.RecurringCharges[0].Amount > 0)
	}

	node, err := m.PurchaseReservedNodeOffering(ctx, offerings[0].ID, nil)
	requireNoError(t, err)

	node.Offering.RecurringCharges[0].Frequency = "changed"

	nodes, err := m.DescribeReservedNodes(ctx, node.ID)
	requireNoError(t, err)
	assertEqual(t, "Hourly", nodes[0].Offering.RecurringCharges[0].Frequency)

	options, err := m.DescribeOrderableClusterOptions(ctx, "", "")
	requireNoError(t, err)

	for i := range options {
		assertEqual(t, "VPC", strings.Join(options[i].SupportedPlatforms, " "))
	}
}
