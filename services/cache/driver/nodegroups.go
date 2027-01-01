package driver

import (
	"context"
	"time"
)

// NodeGroupMember is one cache node of a shard. Role is "primary" or "replica".
type NodeGroupMember struct {
	ClusterID        string
	NodeID           string
	Role             string
	AvailabilityZone string
}

// NodeGroup is one shard of a replication group: a primary plus its replicas.
// Slots is the hash-slot range ("0-8191") a cluster-mode-enabled shard owns;
// empty for cluster mode disabled. PrimaryAddress/ReaderAddress are only set
// for cluster mode disabled. AWS-only.
type NodeGroup struct {
	ID             string
	Status         string
	Slots          string
	PrimaryAddress string
	PrimaryPort    int
	ReaderAddress  string
	ReaderPort     int
	Members        []NodeGroupMember
}

// NodeGroupConfig is a NodeGroupConfiguration entry of CreateReplicationGroup.
// ReplicaCount is nil when the caller did not set it. AWS-only.
type NodeGroupConfig struct {
	ID           string
	Slots        string
	PrimaryAZ    string
	ReplicaCount *int
	ReplicaAZs   []string
}

// ReshardingConfig names the availability zones of a shard added by
// ModifyReplicationGroupShardConfiguration.
type ReshardingConfig struct {
	NodeGroupID string
	AZs         []string
}

// ShardConfigChange is a ModifyReplicationGroupShardConfiguration request.
type ShardConfigChange struct {
	NodeGroupCount int
	ToRemove       []string
	ToRetain       []string
	Resharding     []ReshardingConfig
}

// ShardReplicaCount is a ConfigureShard entry of Increase/DecreaseReplicaCount.
type ShardReplicaCount struct {
	NodeGroupID     string
	NewReplicaCount int
	AZs             []string
}

// ReplicaCountChange is an Increase/DecreaseReplicaCount request. NewReplicaCount
// is nil when only PerShard (or ReplicasToRemove) is given.
type ReplicaCountChange struct {
	Increase         bool
	NewReplicaCount  *int
	PerShard         []ShardReplicaCount
	ReplicasToRemove []string
}

// ShardManager is an OPTIONAL AWS-only capability, discovered by type assertion, for shards, replica scaling and failover.
type ShardManager interface {
	ModifyReplicationGroupShardConfiguration(ctx context.Context, id string, change *ShardConfigChange) (*ReplicationGroup, error)
	SetReplicaCount(ctx context.Context, id string, change *ReplicaCountChange) (*ReplicationGroup, error)
	TestFailover(ctx context.Context, id, nodeGroupID string) (*ReplicationGroup, error)
}

// Event is an ElastiCache event (DescribeEvents).
type Event struct {
	SourceID   string
	SourceType string
	Message    string
	Date       time.Time
}

// EventFilter narrows DescribeEvents. Window, when set, is the look-back from
// now; with neither Start nor Window the window is the last hour, as on AWS.
type EventFilter struct {
	SourceID   string
	SourceType string
	Start      time.Time
	End        time.Time
	Window     time.Duration
}

// EventLog is an OPTIONAL AWS-only capability serving DescribeEvents.
type EventLog interface {
	DescribeEvents(ctx context.Context, filter *EventFilter) ([]Event, error)
}
