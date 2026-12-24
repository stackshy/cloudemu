package elasticache

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intp(n int) *int { return &n }

func createClustered(t *testing.T, m *Mock, id string, shards, replicas int) *driver.ReplicationGroup {
	t.Helper()

	rg, err := m.CreateReplicationGroup(context.Background(), driver.ReplicationGroupConfig{
		ID: id, NumNodeGroups: shards, ReplicasPerNodeGroup: intp(replicas), AutomaticFailoverEnabled: true,
		ParameterGroupName: "default.redis7.cluster.on",
	})
	require.NoError(t, err)

	return rg
}

func TestCreateClusterModeGroup(t *testing.T) {
	m, _ := newTestMock()
	rg := createClustered(t, m, "cm", 3, 1)

	assert.True(t, rg.ClusterEnabled)
	assert.Equal(t, "enabled", rg.ClusterMode)
	assert.Equal(t, []string{"cm-0001-001", "cm-0001-002", "cm-0002-001", "cm-0002-002", "cm-0003-001", "cm-0003-002"}, rg.MemberClusters)
	assert.Equal(t, 6, rg.NumCacheNodes)
	assert.NotEmpty(t, rg.ConfigurationAddress)
	assert.Empty(t, rg.PrimaryAddress)
	require.Len(t, rg.NodeGroups, 3)
	assert.Equal(t, "0-5461", rg.NodeGroups[0].Slots)
	assert.Equal(t, "5462-10922", rg.NodeGroups[1].Slots)
	assert.Equal(t, "10923-16383", rg.NodeGroups[2].Slots)
	assert.Equal(t, "primary", rg.NodeGroups[0].Members[0].Role)
	assert.Equal(t, "replica", rg.NodeGroups[0].Members[1].Role)

	// Members are describable as single-node cache clusters.
	info, err := m.GetCache(context.Background(), "cm-0002-002")
	require.NoError(t, err)
	assert.Equal(t, "cm", info.ReplicationGroupID)
}

func TestCreateClusterModeValidation(t *testing.T) {
	tests := []struct {
		name string
		cfg  driver.ReplicationGroupConfig
		code string
	}{
		{"failover required", driver.ReplicationGroupConfig{ID: "a", NumNodeGroups: 2}, FaultInvalidParameterCombination},
		{"nodes with shards", driver.ReplicationGroupConfig{ID: "a", NumNodeGroups: 2, NumCacheNodes: 2, AutomaticFailoverEnabled: true},
			FaultInvalidParameterCombination},
		{"too many shards", driver.ReplicationGroupConfig{ID: "a", NumNodeGroups: 91, AutomaticFailoverEnabled: true},
			FaultNodeGroupsQuotaExceeded},
		{"too many replicas", driver.ReplicationGroupConfig{ID: "a", NumNodeGroups: 2, ReplicasPerNodeGroup: intp(6), AutomaticFailoverEnabled: true},
			FaultInvalidParameterValue},
		{"failover single node", driver.ReplicationGroupConfig{ID: "a", NumCacheNodes: 1, AutomaticFailoverEnabled: true},
			FaultInvalidParameterCombination},
		{"multi-az without failover", driver.ReplicationGroupConfig{ID: "a", NumCacheNodes: 2, MultiAZEnabled: true},
			FaultInvalidParameterCombination},
		{"bad slots", driver.ReplicationGroupConfig{ID: "a", AutomaticFailoverEnabled: true, ClusterMode: "enabled", NodeGroups: []driver.NodeGroupConfig{
			{Slots: "0-100"}, {Slots: "200-16383"},
		}}, FaultInvalidParameterValue},
		{"bad cluster mode", driver.ReplicationGroupConfig{ID: "a", ClusterMode: "maybe"}, FaultInvalidParameterValue},
		{"unknown user group", driver.ReplicationGroupConfig{ID: "a", UserGroupIDs: []string{"nope"}, TransitEncryptionEnabled: true},
			FaultUserGroupNotFound},
		{"user group needs tls", driver.ReplicationGroupConfig{ID: "a", UserGroupIDs: []string{"nope"}}, FaultInvalidParameterCombination},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newTestMock()
			_, err := m.CreateReplicationGroup(context.Background(), tt.cfg)
			require.Error(t, err)
			assert.Equal(t, tt.code, faultCode(err))
		})
	}
}

func TestNodeGroupConfiguration(t *testing.T) {
	m, _ := newTestMock()

	rg, err := m.CreateReplicationGroup(context.Background(), driver.ReplicationGroupConfig{
		ID: "cfg", AutomaticFailoverEnabled: true, ClusterMode: "enabled",
		NodeGroups: []driver.NodeGroupConfig{
			{ID: "1", Slots: "0-999", ReplicaCount: intp(2), PrimaryAZ: "us-east-1c", ReplicaAZs: []string{"us-east-1a", "us-east-1b"}},
			{ID: "7", Slots: "1000-16383", ReplicaCount: intp(0)},
		},
	})
	require.NoError(t, err)
	require.Len(t, rg.NodeGroups, 2)
	assert.Equal(t, "0007", rg.NodeGroups[1].ID)
	assert.Equal(t, []string{"cfg-0001-001", "cfg-0001-002", "cfg-0001-003", "cfg-0007-001"}, rg.MemberClusters)
	assert.Equal(t, "us-east-1c", rg.NodeGroups[0].Members[0].AvailabilityZone)
	assert.Equal(t, "us-east-1b", rg.NodeGroups[0].Members[2].AvailabilityZone)
}

func TestMultiAZ(t *testing.T) {
	m, _ := newTestMock()
	rg, err := m.CreateReplicationGroup(context.Background(), driver.ReplicationGroupConfig{
		ID: "maz", NumCacheNodes: 2, AutomaticFailoverEnabled: true, MultiAZEnabled: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "enabled", rg.MultiAZ)
	assert.False(t, rg.ClusterEnabled)
	assert.Equal(t, "disabled", rg.ClusterMode)
	assert.NotEmpty(t, rg.PrimaryAddress)
}

func TestShardConfiguration(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createClustered(t, m, "sh", 2, 1)

	t.Run("scale out", func(t *testing.T) {
		rg, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 3})
		require.NoError(t, err)
		require.Len(t, rg.NodeGroups, 3)
		assert.Equal(t, "0003", rg.NodeGroups[2].ID)
		assert.Equal(t, "10923-16383", rg.NodeGroups[2].Slots)
		assert.Len(t, rg.MemberClusters, 6)
	})

	t.Run("rebalance of balanced keyspace fails", func(t *testing.T) {
		_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 3})
		assert.Equal(t, FaultInvalidParameterValue, faultCode(err))
	})

	t.Run("scale in needs remove or retain", func(t *testing.T) {
		_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 2})
		assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))
	})

	t.Run("remove unknown shard", func(t *testing.T) {
		_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 2, ToRemove: []string{"0009"}})
		assert.Equal(t, FaultInvalidParameterValue, faultCode(err))
	})

	t.Run("remove shard keeps others and reslots", func(t *testing.T) {
		rg, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 2, ToRemove: []string{"0002"}})
		require.NoError(t, err)
		require.Len(t, rg.NodeGroups, 2)
		assert.Equal(t, "0001", rg.NodeGroups[0].ID)
		assert.Equal(t, "0003", rg.NodeGroups[1].ID)
		assert.Equal(t, "0-8191", rg.NodeGroups[0].Slots)
		assert.Equal(t, "8192-16383", rg.NodeGroups[1].Slots)
		assert.Equal(t, []string{"sh-0001-001", "sh-0001-002", "sh-0003-001", "sh-0003-002"}, rg.MemberClusters)

		_, err = m.GetCache(ctx, "sh-0002-001")
		assert.Error(t, err)
	})

	t.Run("cannot remove last shard", func(t *testing.T) {
		_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "sh", &driver.ShardConfigChange{NodeGroupCount: 0})
		assert.Equal(t, FaultInvalidParameterValue, faultCode(err))
	})

	t.Run("retain", func(t *testing.T) {
		m2, _ := newTestMock()
		createClustered(t, m2, "r", 3, 0)
		rg, err := m2.ModifyReplicationGroupShardConfiguration(ctx, "r", &driver.ShardConfigChange{NodeGroupCount: 1, ToRetain: []string{"2"}})
		require.NoError(t, err)
		require.Len(t, rg.NodeGroups, 1)
		assert.Equal(t, "0002", rg.NodeGroups[0].ID)
		assert.Equal(t, "0-16383", rg.NodeGroups[0].Slots)
	})
}

func TestShardConfigurationErrors(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.ModifyReplicationGroupShardConfiguration(ctx, "missing", &driver.ShardConfigChange{NodeGroupCount: 2})
	assert.Equal(t, FaultReplicationGroupNotFound, faultCode(err))

	_, err = m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "plain", NumCacheNodes: 2})
	require.NoError(t, err)

	_, err = m.ModifyReplicationGroupShardConfiguration(ctx, "plain", &driver.ShardConfigChange{NodeGroupCount: 2})
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))

	createClustered(t, m, "cm", 2, 0)

	_, err = m.ModifyReplicationGroupShardConfiguration(ctx, "cm", &driver.ShardConfigChange{NodeGroupCount: 91})
	assert.Equal(t, FaultNodeGroupsQuotaExceeded, faultCode(err))

	_, err = m.ModifyReplicationGroupShardConfiguration(ctx, "cm", &driver.ShardConfigChange{NodeGroupCount: 3, ToRemove: []string{"0001"}})
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))
}

func TestRebalanceUnbalancedKeyspace(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "ub", AutomaticFailoverEnabled: true, ClusterMode: "enabled",
		NodeGroups: []driver.NodeGroupConfig{{Slots: "0-99"}, {Slots: "100-16383"}},
	})
	require.NoError(t, err)

	rg, err := m.ModifyReplicationGroupShardConfiguration(ctx, "ub", &driver.ShardConfigChange{NodeGroupCount: 2})
	require.NoError(t, err)
	assert.Equal(t, "0-8191", rg.NodeGroups[0].Slots)
}

func TestReplicaCount(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createClustered(t, m, "rc", 2, 1)

	rg, err := m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true, NewReplicaCount: intp(2)})
	require.NoError(t, err)
	assert.Len(t, rg.MemberClusters, 6)

	rg, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true,
		PerShard: []driver.ShardReplicaCount{{NodeGroupID: "0001", NewReplicaCount: 3}}})
	require.NoError(t, err)
	assert.Len(t, rg.NodeGroups[0].Members, 4)
	assert.Len(t, rg.NodeGroups[1].Members, 3)

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true,
		PerShard: []driver.ShardReplicaCount{{NodeGroupID: "0002", NewReplicaCount: 2}}})
	assert.Equal(t, FaultNoOperation, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true, NewReplicaCount: intp(1)})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true, NewReplicaCount: intp(6)})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{NewReplicaCount: intp(5)})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{})
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{Increase: true,
		PerShard: []driver.ShardReplicaCount{{NodeGroupID: "0042", NewReplicaCount: 3}}})
	assert.Equal(t, FaultNodeGroupNotFound, faultCode(err))

	rg, err = m.SetReplicaCount(ctx, "rc", &driver.ReplicaCountChange{NewReplicaCount: intp(0)})
	require.NoError(t, err)
	assert.Len(t, rg.MemberClusters, 2)

	// Removing named replicas.
	m2, _ := newTestMock()
	createClustered(t, m2, "x", 1, 2)

	rg, err = m2.SetReplicaCount(ctx, "x", &driver.ReplicaCountChange{ReplicasToRemove: []string{"x-0001-002"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"x-0001-001", "x-0001-003"}, rg.MemberClusters)

	_, err = m2.SetReplicaCount(ctx, "x", &driver.ReplicaCountChange{ReplicasToRemove: []string{"x-0001-001"}})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))
}

func TestDecreaseBelowMultiAZMinimum(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "maz", NumCacheNodes: 2, AutomaticFailoverEnabled: true, MultiAZEnabled: true,
	})
	require.NoError(t, err)

	_, err = m.SetReplicaCount(ctx, "maz", &driver.ReplicaCountChange{NewReplicaCount: intp(0)})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))
}

func TestTestFailover(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()

	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "f", NumCacheNodes: 3, AutomaticFailoverEnabled: true})
	require.NoError(t, err)

	rg, err := m.TestFailover(ctx, "f", "0001")
	require.NoError(t, err)
	assert.Equal(t, "replica", rg.NodeGroups[0].Members[0].Role)
	assert.Equal(t, "primary", rg.NodeGroups[0].Members[1].Role)

	events, err := m.DescribeEvents(ctx, &driver.EventFilter{SourceType: "replication-group", SourceID: "f"})
	require.NoError(t, err)

	var msgs []string
	for _, e := range events {
		msgs = append(msgs, e.Message)
	}

	assert.Contains(t, msgs, "Test Failover API called for node group 0001")
	assert.Contains(t, msgs, "Failover from primary node f-001 to replica node f-002 completed")

	_, err = m.TestFailover(ctx, "f", "0002")
	assert.Equal(t, FaultNodeGroupNotFound, faultCode(err))

	_, err = m.TestFailover(ctx, "f", "abc")
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.TestFailover(ctx, "nope", "0001")
	assert.Equal(t, FaultReplicationGroupNotFound, faultCode(err))

	// No replica / no failover.
	_, err = m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "solo"})
	require.NoError(t, err)

	_, err = m.TestFailover(ctx, "solo", "0001")
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))

	// Rate limit: 15 per rolling 24h.
	for i := 0; i < failoverLimit-1; i++ {
		_, err = m.TestFailover(ctx, "f", "0001")
		require.NoError(t, err)
	}

	_, err = m.TestFailover(ctx, "f", "0001")
	assert.Equal(t, FaultAPICallRateExceeded, faultCode(err))
	assert.True(t, cerrors.IsThrottled(err))

	fc.Advance(25 * time.Hour)

	_, err = m.TestFailover(ctx, "f", "0001")
	assert.NoError(t, err)
}

func TestClusterModeRetainPrimaryRejected(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createClustered(t, m, "cm", 2, 0)

	err := m.DeleteReplicationGroup(ctx, "cm", driver.DeleteReplicationGroupOptions{RetainPrimaryCluster: true})
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))
	assert.NoError(t, m.DeleteReplicationGroup(ctx, "cm", driver.DeleteReplicationGroupOptions{}))
}

func TestModifyRGResizesNodeGroup(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "p", NumCacheNodes: 2})
	require.NoError(t, err)

	rg, err := m.ModifyReplicationGroup(ctx, "p", 4)
	require.NoError(t, err)
	assert.Equal(t, []string{"p-001", "p-002", "p-003", "p-004"}, rg.MemberClusters)

	rg, err = m.ModifyReplicationGroup(ctx, "p", 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"p-001", "p-002"}, rg.MemberClusters)

	createClustered(t, m, "cm", 2, 0)
	_, err = m.ModifyReplicationGroup(ctx, "cm", 3)
	assert.Equal(t, FaultInvalidParameterCombination, faultCode(err))
}

func TestPersistRoundTripNodeGroups(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createClustered(t, m, "cm", 2, 1)

	_, err := m.TestFailover(ctx, "cm", "0001")
	require.NoError(t, err)

	data, err := m.Snapshot(ctx, false)
	require.NoError(t, err)

	m2, _ := newTestMock()
	require.NoError(t, m2.Restore(ctx, data))

	got, err := m2.DescribeReplicationGroups(ctx, []string{"cm"})
	require.NoError(t, err)
	require.Len(t, got[0].NodeGroups, 2)
	assert.Equal(t, "primary", got[0].NodeGroups[0].Members[1].Role)

	events, _ := m2.DescribeEvents(ctx, &driver.EventFilter{})
	assert.NotEmpty(t, events)
}

func TestUpgradeLegacyGroups(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	m.replicationGroups.Set("old", driver.ReplicationGroup{
		ID: "old", ARN: "arn:aws:elasticache:us-east-1:1:replicationgroup:old", MemberClusters: []string{"old-001", "old-002"},
	})
	m.upgradeLegacyGroups()

	rg, err := m.DescribeReplicationGroups(ctx, []string{"old"})
	require.NoError(t, err)
	require.Len(t, rg[0].NodeGroups, 1)
	assert.Equal(t, "replica", rg[0].NodeGroups[0].Members[1].Role)
}

func TestClusterModeGroupUsesEngineForConfigurationEndpoint(t *testing.T) {
	eng := &recordingCacheEngine{host: "127.0.0.1", port: 6411}
	m := New(config.NewOptions(config.WithCacheEngine(eng)))

	rg := createClustered(t, m, "cm", 2, 1)
	assert.Equal(t, "127.0.0.1", rg.ConfigurationAddress)
	assert.Equal(t, 6411, rg.ConfigurationPort)
	require.Len(t, eng.provisioned, 1)

	require.NoError(t, m.DeleteReplicationGroup(context.Background(), "cm", driver.DeleteReplicationGroupOptions{}))
	assert.Equal(t, []string{"cm"}, eng.deprovisioned)
}

func TestModifyReplicationGroupWithEngineConfigured(t *testing.T) {
	ctx := context.Background()
	eng := &recordingCacheEngine{host: "127.0.0.1", port: 6412}
	m := New(config.NewOptions(config.WithCacheEngine(eng)))

	rg, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{ID: "e", NumCacheNodes: 2, AutomaticFailoverEnabled: true})
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", rg.PrimaryAddress)

	rg, err = m.ModifyReplicationGroup(ctx, "e", 3)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", rg.PrimaryAddress, "the engine endpoint survives a resize")
	assert.Equal(t, 6412, rg.PrimaryPort)
	assert.Len(t, rg.MemberClusters, 3)

	rg, err = m.SetReplicaCount(ctx, "e", &driver.ReplicaCountChange{Increase: true, NewReplicaCount: intp(3)})
	require.NoError(t, err)
	assert.Equal(t, 6412, rg.PrimaryPort)

	_, err = m.TestFailover(ctx, "e", "0001")
	require.NoError(t, err)

	got, err := m.DescribeReplicationGroups(ctx, []string{"e"})
	require.NoError(t, err)
	assert.Equal(t, 6412, got[0].PrimaryPort)
	assert.Len(t, eng.provisioned, 1, "modify never re-provisions the engine")
	assert.Empty(t, eng.deprovisioned)
}

func TestRestoreReplacesRuntimeState(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	old, err := m.Snapshot(ctx, false)
	require.NoError(t, err)

	mkUser(t, m, "runtime", "runtime")
	createTestCache(t, m, "c1")
	createClustered(t, m, "cm", 1, 0)

	_, err = m.CreateServerlessCache(ctx, &driver.ServerlessCacheConfig{Name: "sc", Engine: "redis"})
	require.NoError(t, err)
	_, err = m.CreateServerlessCacheSnapshot(ctx, "snap", "sc", "", nil)
	require.NoError(t, err)

	require.NoError(t, m.Restore(ctx, old))

	users, err := m.DescribeUsers(ctx, "", "")
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "default", users[0].ID, "the built-in default user is kept")

	caches, _ := m.ListCaches(ctx, scope.Scope{})
	assert.Empty(t, caches)

	groups, _ := m.DescribeReplicationGroups(ctx, nil)
	assert.Empty(t, groups)

	scs, _ := m.DescribeServerlessCaches(ctx, "")
	assert.Empty(t, scs)

	snaps, _ := m.DescribeServerlessCacheSnapshots(ctx, "", "", "")
	assert.Empty(t, snaps)

	events, _ := m.DescribeEvents(ctx, &driver.EventFilter{Window: 24 * time.Hour})
	assert.Empty(t, events)
}

func TestUserARNsUseRequestRegion(t *testing.T) {
	m, _ := newTestMock()
	ctx := regionctx.WithRegion(context.Background(), "eu-west-1")

	u, err := m.CreateUser(ctx, &driver.UserConfig{
		ID: "u", Name: "u", Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true,
	})
	require.NoError(t, err)
	assert.Contains(t, u.ARN, ":eu-west-1:")

	g, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"default"}})
	require.NoError(t, err)
	assert.Contains(t, g.ARN, ":eu-west-1:")

	got, err := m.DescribeUsers(context.Background(), "u", "")
	require.NoError(t, err)
	assert.Contains(t, got[0].ARN, ":eu-west-1:", "describe keeps the creation region")
}

func TestDecreaseMultiAZMinimumClusterMode(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "maz", NumNodeGroups: 2, ReplicasPerNodeGroup: intp(2), AutomaticFailoverEnabled: true, MultiAZEnabled: true,
		ParameterGroupName: "default.redis7.cluster.on",
	})
	require.NoError(t, err)

	// All shards, one shard and removal of named replicas must each keep one replica.
	_, err = m.SetReplicaCount(ctx, "maz", &driver.ReplicaCountChange{NewReplicaCount: intp(0)})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "maz", &driver.ReplicaCountChange{
		PerShard: []driver.ShardReplicaCount{{NodeGroupID: "0001", NewReplicaCount: 0}},
	})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	_, err = m.SetReplicaCount(ctx, "maz", &driver.ReplicaCountChange{
		ReplicasToRemove: []string{"maz-0001-002", "maz-0001-003"},
	})
	assert.Equal(t, FaultInvalidParameterValue, faultCode(err))

	rg, err := m.SetReplicaCount(ctx, "maz", &driver.ReplicaCountChange{NewReplicaCount: intp(1)})
	require.NoError(t, err)
	assert.Len(t, rg.MemberClusters, 4)

	// Scaling shards never produces a replica-less shard: new shards copy the
	// replica count of the existing ones.
	rg, err = m.ModifyReplicationGroupShardConfiguration(ctx, "maz", &driver.ShardConfigChange{NodeGroupCount: 3})
	require.NoError(t, err)

	for i := range rg.NodeGroups {
		assert.Len(t, rg.NodeGroups[i].Members, 2)
	}

	// Without Multi-AZ a cluster-mode group may drop to no replicas.
	_, err = m.CreateReplicationGroup(ctx, driver.ReplicationGroupConfig{
		ID: "nomaz", NumNodeGroups: 2, ReplicasPerNodeGroup: intp(1), AutomaticFailoverEnabled: true,
		ParameterGroupName: "default.redis7.cluster.on",
	})
	require.NoError(t, err)

	rg, err = m.SetReplicaCount(ctx, "nomaz", &driver.ReplicaCountChange{NewReplicaCount: intp(0)})
	require.NoError(t, err)
	assert.Len(t, rg.MemberClusters, 2)
}
