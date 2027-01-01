package memorydb

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))

	return New(opts)
}

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func i32p(v int32) *int32 { return &v }

func boolp(v bool) *bool { return &v }

func TestClusterShardTopologyLimits(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "too-many-shards", NumShards: maxShardsPerCluster + 1,
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("NumShards over limit: got %v, want InvalidArgument", err)
	}

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "too-many-replicas", NumShards: 1, NumReplicasPerShard: i32p(maxReplicasPerShard + 1),
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ReplicasPerShard over limit: got %v, want InvalidArgument", err)
	}

	// At the limits it succeeds.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "at-limit", NumShards: 1, NumReplicasPerShard: i32p(maxReplicasPerShard),
	}); err != nil {
		t.Fatalf("at-limit create: unexpected error %v", err)
	}
}

func TestClusterLifecycleAndTopology(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "c1", NumShards: 2, NumReplicasPerShard: i32p(1), TLSEnabled: boolp(true),
	})
	requireNoError(t, err)

	if c.Status != mdbdriver.StatusAvailable || c.ACLName != "open-access" || c.ParameterGroupName != "default.memorydb-redis7" {
		t.Fatalf("cluster defaults wrong: %+v", c)
	}

	// Topology: 2 shards, each 2 nodes (primary+replica) with endpoints; cluster endpoint set.
	if len(c.Shards) != 2 || len(c.Shards[0].Nodes) != 2 {
		t.Fatalf("topology wrong: %d shards, %d nodes", len(c.Shards), len(c.Shards[0].Nodes))
	}

	if c.Shards[0].Nodes[0].Endpoint.Address == "" || c.Shards[0].Nodes[0].Endpoint.Port != defaultPort {
		t.Errorf("node endpoint not populated: %+v", c.Shards[0].Nodes[0].Endpoint)
	}

	if c.ClusterEndpoint.Address == "" {
		t.Error("cluster endpoint not populated")
	}

	// The default ACL now records the cluster.
	acls, err := m.DescribeACLs(ctx, []string{"open-access"})
	requireNoError(t, err)

	if len(acls[0].Clusters) != 1 || acls[0].Clusters[0] != "c1" {
		t.Errorf("ACL not linked to cluster: %+v", acls[0].Clusters)
	}

	// Duplicate create rejected.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"}); err == nil {
		t.Error("duplicate cluster: expected AlreadyExists")
	}

	// Failover works (has a replica); node-type updates listed.
	if _, err := m.FailoverShard(ctx, "c1", "0001"); err != nil {
		t.Errorf("FailoverShard: %v", err)
	}

	// c1 uses the default db.t4g.small, the smallest node in its family, so it
	// can only scale up (to db.t4g.medium) and has nothing to scale down to.
	up, down, err := m.ListAllowedNodeTypeUpdates(ctx, "c1")
	requireNoError(t, err)

	if len(up) != 1 || up[0] != "db.t4g.medium" {
		t.Errorf("scale-up = %v, want [db.t4g.medium]", up)
	}

	if len(down) != 0 {
		t.Errorf("scale-down = %v, want empty for the smallest node type", down)
	}

	// Delete cluster + verify ACL detached.
	if _, err := m.DeleteCluster(ctx, "c1", ""); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	acls, _ = m.DescribeACLs(ctx, []string{"open-access"})
	if len(acls[0].Clusters) != 0 {
		t.Errorf("ACL still linked after cluster delete: %v", acls[0].Clusters)
	}
}

func TestClusterReferenceValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	// A dangling sibling reference returns a NotFound error of its kind so the
	// wire layer can emit the specific <Kind>NotFoundFault the SDK models.
	cases := []struct {
		name string
		cfg  mdbdriver.CreateClusterConfig
		kind string
	}{
		{"acl", mdbdriver.CreateClusterConfig{Name: "c", ACLName: "ghost"}, "ACL"},
		{"pg", mdbdriver.CreateClusterConfig{Name: "c", ParameterGroupName: "ghost"}, "ParameterGroup"},
		{"subnet", mdbdriver.CreateClusterConfig{Name: "c", SubnetGroupName: "ghost"}, "SubnetGroup"},
	}

	for _, tc := range cases {
		_, err := m.CreateCluster(ctx, tc.cfg)

		if got := cerrors.ReasonOf(err); !cerrors.IsNotFound(err) || got != tc.kind+"NotFoundFault" {
			t.Errorf("%s: %v with reason %q, want NotFound with %sNotFoundFault", tc.name, err, got, tc.kind)
		}
	}
}

func TestCreateClusterDefaults(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	// TLSEnabled and NumReplicasPerShard omitted: AWS defaults are TLS on and
	// 1 replica/shard (2 nodes) with MultiAZ.
	def, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "def", NumShards: 2, Port: 6380})
	requireNoError(t, err)

	if !def.TLSEnabled {
		t.Error("TLSEnabled default = false, want true")
	}

	if def.AvailabilityMode != "MultiAZ" || def.Shards[0].NumberOfNodes != 2 {
		t.Errorf("default topology: mode=%q nodes/shard=%d, want MultiAZ / 2", def.AvailabilityMode, def.Shards[0].NumberOfNodes)
	}

	if def.Shards[0].Nodes[0].Endpoint.Port != 6380 || def.ClusterEndpoint.Port != 6380 {
		t.Errorf("custom port not on node endpoint: node=%d cluster=%d",
			def.Shards[0].Nodes[0].Endpoint.Port, def.ClusterEndpoint.Port)
	}

	// Explicit TLSEnabled=false and NumReplicasPerShard=0 are preserved.
	exp, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "exp", NumShards: 2, NumReplicasPerShard: i32p(0), TLSEnabled: boolp(false),
	})
	requireNoError(t, err)

	if exp.TLSEnabled {
		t.Error("explicit TLSEnabled=false not preserved")
	}

	if exp.AvailabilityMode != "SingleAZ" || exp.Shards[0].NumberOfNodes != 1 {
		t.Errorf("explicit-0 topology: mode=%q nodes/shard=%d, want SingleAZ / 1", exp.AvailabilityMode, exp.Shards[0].NumberOfNodes)
	}
}

func TestMultiRegionParentLinkage(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mrc, err := m.CreateMultiRegionCluster(ctx, mdbdriver.CreateMultiRegionClusterConfig{NameSuffix: "g", NumShards: 1})
	requireNoError(t, err)

	// A cluster referencing a non-existent MRC is rejected.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "bad", MultiRegionClusterName: "virtual-nope"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("dangling MRC ref: got %v, want InvalidArgument", err)
	}

	// A valid regional member registers into the MRC and blocks its delete.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "regional", MultiRegionClusterName: mrc.Name}); err != nil {
		t.Fatalf("CreateCluster (member): %v", err)
	}

	if _, err := m.DeleteMultiRegionCluster(ctx, mrc.Name); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("delete MRC with member: got %v, want FailedPrecondition", err)
	}

	// Removing the member unblocks the MRC delete.
	if _, err := m.DeleteCluster(ctx, "regional", ""); err != nil {
		t.Fatalf("DeleteCluster (member): %v", err)
	}

	if _, err := m.DeleteMultiRegionCluster(ctx, mrc.Name); err != nil {
		t.Fatalf("delete MRC after member removed: %v", err)
	}
}

func TestRestorePreservesTopology(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{
		Name: "src", NumShards: 2, NumReplicasPerShard: i32p(2), TLSEnabled: boolp(true),
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.CreateSnapshot(ctx, mdbdriver.CreateSnapshotConfig{Name: "snap", ClusterName: "src"}); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	restored, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "dst", SnapshotName: "snap"})
	requireNoError(t, err)

	// Replica count (nodes-per-shard) and TLS are inherited from the snapshot.
	if restored.NumberOfShards != 2 || len(restored.Shards) != 2 || restored.Shards[0].NumberOfNodes != 3 {
		t.Fatalf("restore lost topology: shards=%d nodes/shard=%d", restored.NumberOfShards, restored.Shards[0].NumberOfNodes)
	}

	if !restored.TLSEnabled {
		t.Error("restore lost TLSEnabled")
	}
}

func TestDeleteClusterDuplicateSnapshotRejected(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", NumShards: 1}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.CreateSnapshot(ctx, mdbdriver.CreateSnapshotConfig{Name: "final", ClusterName: "c1"}); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}

	if _, err := m.DeleteCluster(ctx, "c1", "final"); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("delete with existing final snapshot: got %v, want AlreadyExists", err)
	}
}

func TestCreateACLDedupesUsers(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateUser(ctx, mdbdriver.CreateUserConfig{Name: "u1", AccessString: "on ~* +@all"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	acl, err := m.CreateACL(ctx, "acl", []string{"u1", "u1", "u1"}, nil)
	requireNoError(t, err)

	if len(acl.UserNames) != 1 {
		t.Fatalf("ACL user names not deduped: %v", acl.UserNames)
	}
}

func TestUserPasswordLength(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	short := strings.Repeat("a", 15)
	long := strings.Repeat("a", 129)

	for _, pw := range []string{short, long} {
		_, err := m.CreateUser(ctx, mdbdriver.CreateUserConfig{
			Name: "bad", AccessString: "on ~* +@all", AuthenticationType: "password", Passwords: []string{pw},
		})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("CreateUser with %d-char password: want InvalidArgument, got %v", len(pw), err)
		}
	}

	_, err := m.CreateUser(ctx, mdbdriver.CreateUserConfig{
		Name: "u1", AccessString: "on ~* +@all", AuthenticationType: "password",
		Passwords: []string{strings.Repeat("a", 16), strings.Repeat("b", 128)},
	})
	requireNoError(t, err)

	_, err = m.UpdateUser(ctx, mdbdriver.UpdateUserConfig{
		Name: "u1", AuthenticationType: "password", Passwords: []string{short},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("UpdateUser with short password: want InvalidArgument, got %v", err)
	}

	users, err := m.DescribeUsers(ctx, []string{"u1"})
	requireNoError(t, err)

	if got := users[0].Authentication.PasswordCount; got != 2 {
		t.Fatalf("rejected update changed PasswordCount to %d", got)
	}
}

func TestServiceUpdates(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", NumShards: 1}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	updates, err := m.DescribeServiceUpdates(ctx, "", nil, nil)
	requireNoError(t, err)

	if len(updates) != 1 || updates[0].ClusterName != "c1" || updates[0].Status != "available" {
		t.Fatalf("service updates wrong: %+v", updates)
	}

	processed, unprocessed, err := m.BatchUpdateCluster(ctx, []string{"c1", "ghost"}, defaultServiceUpdate)
	requireNoError(t, err)

	if len(processed) != 1 || processed[0].Name != "c1" {
		t.Fatalf("processed wrong: %+v", processed)
	}

	if len(unprocessed) != 1 || unprocessed[0].ClusterName != "ghost" || unprocessed[0].ErrorType != "ClusterNotFoundFault" {
		t.Fatalf("unprocessed wrong: %+v", unprocessed)
	}
}

func TestFailoverRequiresReplica(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", NumShards: 1, NumReplicasPerShard: i32p(0)}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.FailoverShard(ctx, "c1", "0001"); err == nil {
		t.Error("failover on a replica-less shard: expected FailedPrecondition")
	}

	if _, err := m.FailoverShard(ctx, "c1", "9999"); err == nil {
		t.Error("failover on a missing shard: expected NotFound")
	}
}

func TestACLUserLinkage(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	user, err := m.CreateUser(ctx, mdbdriver.CreateUserConfig{Name: "u1", AccessString: "on ~* +@all"})
	requireNoError(t, err)

	// A user's terminal status is "active", not "available" (MemoryDB reserves
	// "available" for clusters/snapshots); the Terraform user waiter requires it.
	if user.Status != mdbdriver.StatusActive {
		t.Fatalf("user status = %q, want %q", user.Status, mdbdriver.StatusActive)
	}

	acl, err := m.CreateACL(ctx, "acl1", []string{"u1"}, nil)
	requireNoError(t, err)

	if acl.Status != mdbdriver.StatusActive {
		t.Fatalf("ACL status = %q, want %q", acl.Status, mdbdriver.StatusActive)
	}

	if len(acl.UserNames) != 1 {
		t.Fatalf("ACL users: %+v", acl.UserNames)
	}

	// Attach the ACL to a cluster → ACL delete blocked.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", ACLName: "acl1"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.DeleteACL(ctx, "acl1"); err == nil {
		t.Error("delete ACL attached to cluster: expected FailedPrecondition")
	}

	// ACL over a missing user rejected.
	if _, err := m.CreateACL(ctx, "acl2", []string{"ghost"}, nil); err == nil {
		t.Error("ACL over missing user: expected NotFound")
	}

	// Update ACL removes the user; then user delete works.
	if _, err := m.UpdateACL(ctx, "acl1", nil, []string{"u1"}); err != nil {
		t.Fatalf("UpdateACL: %v", err)
	}

	deleted, err := m.DeleteUser(ctx, "u1")
	if err != nil {
		t.Errorf("delete user after ACL removal: %v", err)
	} else if deleted.Status != mdbdriver.StatusDeleting {
		t.Errorf("delete-user status = %q, want %q", deleted.Status, mdbdriver.StatusDeleting)
	}

	// The default open-access ACL a real account ships with is reported "active".
	acls, err := m.DescribeACLs(ctx, []string{"open-access"})
	requireNoError(t, err)

	if len(acls) != 1 || acls[0].Status != mdbdriver.StatusActive {
		t.Fatalf("open-access ACL = %+v, want status %q", acls, mdbdriver.StatusActive)
	}
}

func TestParameterGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateParameterGroup(ctx, "pg1", "memorydb_redis7", "custom", nil); err != nil {
		t.Fatalf("CreateParameterGroup: %v", err)
	}

	if _, err := m.UpdateParameterGroup(ctx, "pg1", []mdbdriver.ParameterNameValue{{Name: "maxmemory-policy", Value: "allkeys-lru"}}); err != nil {
		t.Fatalf("UpdateParameterGroup: %v", err)
	}

	params, err := m.DescribeParameters(ctx, "pg1")
	requireNoError(t, err)

	var sawOverride bool
	for _, p := range params {
		if p.Name == "maxmemory-policy" && p.Value == "allkeys-lru" {
			sawOverride = true
		}
	}

	if !sawOverride {
		t.Error("parameter override not reflected in DescribeParameters")
	}

	// Unknown parameter rejected.
	if _, err := m.UpdateParameterGroup(ctx, "pg1", []mdbdriver.ParameterNameValue{{Name: "bogus", Value: "1"}}); err == nil {
		t.Error("unknown parameter: expected InvalidArgument")
	}

	// Reset restores the default.
	if _, err := m.ResetParameterGroup(ctx, "pg1", true, nil); err != nil {
		t.Fatalf("ResetParameterGroup: %v", err)
	}

	params, _ = m.DescribeParameters(ctx, "pg1")
	for _, p := range params {
		if p.Name == "maxmemory-policy" && p.Value != "noeviction" {
			t.Errorf("reset did not restore default: %q", p.Value)
		}
	}

	// Default parameter group cannot be deleted.
	if _, err := m.DeleteParameterGroup(ctx, "default.memorydb-redis7"); err == nil {
		t.Error("delete default parameter group: expected error")
	}

	// In-use parameter group cannot be deleted.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", ParameterGroupName: "pg1"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.DeleteParameterGroup(ctx, "pg1"); err == nil {
		t.Error("delete in-use parameter group: expected FailedPrecondition")
	}
}

func TestSubnetGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateSubnetGroup(ctx, mdbdriver.CreateSubnetGroupConfig{Name: "sg1", SubnetIDs: []string{"subnet-a", "subnet-b"}}); err != nil {
		t.Fatalf("CreateSubnetGroup: %v", err)
	}

	got, err := m.DescribeSubnetGroups(ctx, []string{"sg1"})
	requireNoError(t, err)

	if len(got[0].Subnets) != 2 || got[0].VpcID == "" {
		t.Errorf("subnet group: %+v", got[0])
	}

	// Empty subnet list rejected.
	if _, err := m.CreateSubnetGroup(ctx, mdbdriver.CreateSubnetGroupConfig{Name: "x"}); err == nil {
		t.Error("empty subnet ids: expected InvalidArgument")
	}

	// In-use subnet group cannot be deleted.
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", SubnetGroupName: "sg1"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := m.DeleteSubnetGroup(ctx, "sg1"); err == nil {
		t.Error("delete in-use subnet group: expected FailedPrecondition")
	}
}

func TestSnapshotsAndRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "src", NumShards: 3, NodeType: "db.r7g.large"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	snap, err := m.CreateSnapshot(ctx, mdbdriver.CreateSnapshotConfig{Name: "snap1", ClusterName: "src"})
	requireNoError(t, err)

	if snap.ClusterConfiguration.NumShards != 3 || snap.ClusterConfiguration.NodeType != "db.r7g.large" {
		t.Errorf("snapshot config not captured: %+v", snap.ClusterConfiguration)
	}

	// Snapshot of a missing cluster rejected.
	if _, err := m.CreateSnapshot(ctx, mdbdriver.CreateSnapshotConfig{Name: "x", ClusterName: "ghost"}); err == nil {
		t.Error("snapshot of missing cluster: expected NotFound")
	}

	// Copy.
	if _, err := m.CopySnapshot(ctx, mdbdriver.CopySnapshotConfig{SourceName: "snap1", TargetName: "snap2"}); err != nil {
		t.Fatalf("CopySnapshot: %v", err)
	}

	snaps, err := m.DescribeSnapshots(ctx, nil, "src")
	requireNoError(t, err)

	if len(snaps) != 2 {
		t.Fatalf("expected 2 snapshots for src, got %d", len(snaps))
	}

	// Restore into a new cluster inherits the shape.
	restored, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "restored", SnapshotName: "snap1"})
	requireNoError(t, err)

	if restored.NumberOfShards != 3 || restored.NodeType != "db.r7g.large" {
		t.Errorf("restore did not inherit shape: %+v", restored)
	}

	if _, err := m.DeleteSnapshot(ctx, "snap1"); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
}

func TestMultiRegionAndReservedNodes(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	mrc, err := m.CreateMultiRegionCluster(ctx, mdbdriver.CreateMultiRegionClusterConfig{NameSuffix: "app", NumShards: 2})
	requireNoError(t, err)

	if mrc.Name != "virtual-app" {
		t.Errorf("multi-region name: %q", mrc.Name)
	}

	if _, err := m.UpdateMultiRegionCluster(ctx, "virtual-app", "db.r7g.xlarge", "", nil); err != nil {
		t.Fatalf("UpdateMultiRegionCluster: %v", err)
	}

	if _, err := m.DeleteMultiRegionCluster(ctx, "virtual-app"); err != nil {
		t.Fatalf("DeleteMultiRegionCluster: %v", err)
	}

	// Reserved nodes: offerings + purchase.
	offerings, err := m.DescribeReservedNodesOfferings(ctx)
	requireNoError(t, err)

	if len(offerings) == 0 {
		t.Fatal("expected reserved-node offerings")
	}

	if _, err := m.PurchaseReservedNodesOffering(ctx, offerings[0].OfferingID, "res1", 2); err != nil {
		t.Fatalf("PurchaseReservedNodesOffering: %v", err)
	}

	nodes, err := m.DescribeReservedNodes(ctx)
	requireNoError(t, err)

	if len(nodes) != 1 || nodes[0].NodeCount != 2 {
		t.Errorf("reserved nodes: %+v", nodes)
	}

	if _, err := m.PurchaseReservedNodesOffering(ctx, "ghost", "res2", 1); err == nil {
		t.Error("purchase unknown offering: expected NotFound")
	}
}

func TestClusterResultDoesNotAliasStore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1", Tags: map[string]string{"env": "prod"}}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	got, err := m.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)

	got[0].Tags["env"] = "tampered"
	got[0].Shards[0].Nodes[0].Name = "tampered"

	reread, err := m.DescribeClusters(ctx, []string{"c1"})
	requireNoError(t, err)

	if reread[0].Tags["env"] != "prod" {
		t.Errorf("Tags aliased: %q", reread[0].Tags["env"])
	}

	if reread[0].Shards[0].Nodes[0].Name == "tampered" {
		t.Error("Shards/Nodes aliased")
	}
}

func TestClusterMetricsEmitted(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAccountID("123456789012"))

	m := New(opts)
	cw := cloudwatch.New(opts)
	m.SetMonitoring(cw)

	ctx := context.Background()
	if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	names, err := cw.ListMetrics(ctx, metricsNamespace)
	requireNoError(t, err)

	if len(names) == 0 {
		t.Fatal("expected AWS/MemoryDB metrics to be emitted")
	}
}

func TestTagsAndCatalogs(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "c1"})
	requireNoError(t, err)

	if _, err := m.TagResource(ctx, c.ARN, map[string]string{"team": "data"}); err != nil {
		t.Fatalf("TagResource: %v", err)
	}

	tags, err := m.ListTags(ctx, c.ARN)
	requireNoError(t, err)

	if len(tags) != 1 || tags[0].Key != "team" {
		t.Errorf("tags: %+v", tags)
	}

	if _, err := m.UntagResource(ctx, c.ARN, []string{"team"}); err != nil {
		t.Fatalf("UntagResource: %v", err)
	}

	versions, err := m.DescribeEngineVersions(ctx, "redis", "")
	requireNoError(t, err)

	if len(versions) == 0 {
		t.Error("expected engine versions")
	}

	events, err := m.DescribeEvents(ctx, mdbdriver.EventFilter{})
	requireNoError(t, err)

	if len(events) == 0 {
		t.Error("expected lifecycle events after cluster create")
	}
}

func TestClusterNodeTypeValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	for i, nodeType := range []string{"", "db.t4g.small", "db.r6g.16xlarge", "db.r6gd.xlarge", "db.r7g.large"} {
		name := fmt.Sprintf("c%d", i)

		if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: name, NodeType: nodeType}); err != nil {
			t.Errorf("create with node type %q: %v", nodeType, err)
		}

		updated, err := m.UpdateCluster(ctx, mdbdriver.UpdateClusterConfig{Name: "c0", NodeType: nodeType})
		if err != nil {
			t.Errorf("update to node type %q: %v", nodeType, err)

			continue
		}

		if nodeType != "" && updated.NodeType != nodeType {
			t.Errorf("node type after the update = %q, want %q", updated.NodeType, nodeType)
		}
	}

	for _, nodeType := range []string{"db.bogus.huge", "db.t4g.large", "db.r7g", "r7g.large"} {
		if _, err := m.CreateCluster(ctx, mdbdriver.CreateClusterConfig{Name: "bad", NodeType: nodeType}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("create with node type %q: got %v, want InvalidArgument", nodeType, err)
		}

		if _, err := m.UpdateCluster(ctx, mdbdriver.UpdateClusterConfig{Name: "c0", NodeType: nodeType}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("update to node type %q: got %v, want InvalidArgument", nodeType, err)
		}
	}

	if _, err := m.DescribeClusters(ctx, []string{"bad"}); !cerrors.IsNotFound(err) {
		t.Errorf("the refused cluster exists: %v", err)
	}

	// An update without a node type keeps the last valid one.
	kept, err := m.UpdateCluster(ctx, mdbdriver.UpdateClusterConfig{Name: "c0", Description: "new"})
	if err != nil {
		t.Fatal(err)
	}

	if kept.NodeType != "db.r7g.large" {
		t.Errorf("node type = %q, want db.r7g.large", kept.NodeType)
	}
}
