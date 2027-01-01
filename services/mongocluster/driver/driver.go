// Package driver defines the contract for Azure Cosmos DB for MongoDB vCore
// (Microsoft.DocumentDB/mongoClusters): clusters, their connection strings and
// their firewall rules.
//
// The contract is the ARM control plane; no MongoDB engine runs. A get, a create
// or a list under a missing cluster returns NotFound. A delete reports whether
// the resource existed, because ARM answers the delete of an absent resource
// with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.DocumentDB"
	// ClusterType is the ARM cluster resource type segment.
	ClusterType = "mongoClusters"
)

// MongoClusters manages the clusters and their firewall rules.
//
//cloudemu:primary
type MongoClusters interface {
	// CreateOrUpdateCluster creates a new cluster or updates an existing one.
	// Computed fields (provisioningState, clusterStatus, connectionString) are
	// minted once at create and preserved across updates. Location is immutable in
	// real Azure and is preserved on update. It returns the stored cluster and
	// whether it was newly created.
	CreateOrUpdateCluster(
		ctx context.Context, sub, rg, name, location string, in *ClusterInput,
	) (Cluster, bool, error)
	// GetCluster returns the cluster, or a NotFound error.
	GetCluster(ctx context.Context, sub, rg, name string) (Cluster, error)
	// DeleteCluster removes the cluster, reporting whether it existed.
	DeleteCluster(ctx context.Context, sub, rg, name string) (bool, error)
	// ListClustersByResourceGroup returns every cluster in the group, sorted by name.
	ListClustersByResourceGroup(ctx context.Context, sub, rg string) ([]Cluster, error)
	// ListClustersBySubscription returns every cluster in the subscription, sorted by name.
	ListClustersBySubscription(ctx context.Context, sub string) ([]Cluster, error)
	// ListConnectionStrings returns the cluster's connection strings, the stable, minted default string.
	// It errors with NotFound if the cluster is absent. The returned strings embed
	// a literal "<password>" placeholder, never the secret.
	ListConnectionStrings(ctx context.Context, sub, rg, name string) ([]ConnectionStringEntry, error)
	// CreateOrUpdateFirewallRule stores a rule on an existing cluster, reporting whether it was created.
	// A missing cluster is NotFound.
	CreateOrUpdateFirewallRule(
		ctx context.Context, sub, rg, cluster string, rule *FirewallRule,
	) (FirewallRule, bool, error)
	// GetFirewallRule returns one rule of a cluster.
	GetFirewallRule(ctx context.Context, sub, rg, cluster, name string) (FirewallRule, error)
	// ListFirewallRules returns the rules of a cluster, sorted by name.
	ListFirewallRules(ctx context.Context, sub, rg, cluster string) ([]FirewallRule, error)
	// DeleteFirewallRule removes a rule, reporting whether it existed.
	DeleteFirewallRule(ctx context.Context, sub, rg, cluster, name string) (bool, error)
}

// Compute is the compute tier of a mongo cluster (properties.compute).
type Compute struct {
	Tier string `json:"tier,omitempty"`
}

// Storage is the storage allocation of a mongo cluster (properties.storage).
type Storage struct {
	SizeGb *int64 `json:"sizeGb,omitempty"`
}

// Sharding is the shard layout of a mongo cluster (properties.sharding).
type Sharding struct {
	ShardCount *int32 `json:"shardCount,omitempty"`
}

// HighAvailability is the high-availability mode of a mongo cluster
// (properties.highAvailability). TargetMode is one of Disabled, SameZone or
// ZoneRedundantPreferred.
type HighAvailability struct {
	TargetMode string `json:"targetMode,omitempty"`
}

// Cluster is a stored Microsoft.DocumentDB/mongoClusters resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type Cluster struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`

	AdministratorUserName string            `json:"administratorUserName,omitempty"`
	ServerVersion         string            `json:"serverVersion,omitempty"`
	CreateMode            string            `json:"createMode,omitempty"`
	PublicNetworkAccess   string            `json:"publicNetworkAccess,omitempty"`
	PreviewFeatures       []string          `json:"previewFeatures,omitempty"`
	Compute               *Compute          `json:"compute,omitempty"`
	Storage               *Storage          `json:"storage,omitempty"`
	Sharding              *Sharding         `json:"sharding,omitempty"`
	HighAvailability      *HighAvailability `json:"highAvailability,omitempty"`

	// Computed, stable fields.
	ProvisioningState string `json:"provisioningState"`
	ClusterStatus     string `json:"clusterStatus"`
	ConnectionString  string `json:"connectionString"`
}

// ARMID returns the fully-qualified ARM resource id of the cluster.
func (c *Cluster) ARMID() string {
	return idgen.AzureID(c.Subscription, c.ResourceGroup, ProviderNamespace, ClusterType, c.Name)
}

// ConnectionStringEntry is one named connection string returned by the
// listConnectionStrings action.
type ConnectionStringEntry struct {
	Name             string
	ConnectionString string
	Description      string
}

// ClusterInput carries the mutable fields of a cluster create/update request. The
// pointer/slice fields distinguish "not supplied" (nil, preserve existing) from an
// explicit value, so a PATCH overlays only what it names. AdministratorPassword is
// write-only: it is stored transiently to shape the connection string but never
// echoed.
// RestoreParameters locates the cluster a PointInTimeRestore create copies from.
type RestoreParameters struct {
	SourceResourceID string
	PointInTimeUTC   string
}

type ClusterInput struct {
	Tags                  map[string]string
	AdministratorUserName *string
	AdministratorPassword *string
	ServerVersion         *string
	CreateMode            *string
	RestoreParameters     *RestoreParameters
	PublicNetworkAccess   *string
	PreviewFeatures       []string
	Compute               *Compute
	Storage               *Storage
	Sharding              *Sharding
	HighAvailability      *HighAvailability
}
