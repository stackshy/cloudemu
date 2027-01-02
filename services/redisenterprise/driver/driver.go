// Package driver defines the contract for Azure Managed Redis
// (Microsoft.Cache/redisEnterprise): clusters and their databases.
//
// The contract is the ARM control plane of Azure; the caches of the other clouds
// use the cache driver. A get, a create or a list under a missing cluster
// returns NotFound. A delete reports whether the resource existed, because ARM
// answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Cache"
	// ClusterType is the ARM cluster resource type segment.
	ClusterType = "redisEnterprise"
	// DatabaseType is the ARM child resource type segment.
	DatabaseType = "databases"
	// ReasonInvalidResourceLocation is the ARM error reason returned when an
	// update attempts to change the immutable location of an existing cluster.
	ReasonInvalidResourceLocation = "InvalidResourceLocation"
)

// RedisEnterprise manages the clusters and their databases.
//
//cloudemu:primary
type RedisEnterprise interface {
	// CreateOrUpdateCluster creates a new cluster or updates an existing one.
	// Computed fields (hostName, provisioningState, resourceState, redisVersion,
	// identity ids) are minted once at create and preserved across updates.
	// Location is immutable in real Azure: updating an existing cluster with a
	// different location returns a FailedPrecondition error with reason
	// ReasonInvalidResourceLocation, while keeping the stored spelling when the
	// same location is sent in another casing. A PUT (ClusterReplace) replaces the
	// mutable fields of an existing cluster, dropping omitted tags, zones,
	// identity and non-default settings; a PATCH (ClusterPatch) merges only the
	// fields supplied. It returns the stored cluster and whether it was newly
	// created.
	CreateOrUpdateCluster(
		ctx context.Context, sub, rg, name, location string, in *ClusterInput,
	) (Cluster, bool, error)
	// GetCluster returns the cluster, or a NotFound error.
	GetCluster(ctx context.Context, sub, rg, name string) (Cluster, error)
	// DeleteCluster removes the cluster and cascades to every database under it, reporting whether the cluster existed.
	DeleteCluster(ctx context.Context, sub, rg, name string) (bool, error)
	// ListClustersByResourceGroup returns every cluster in the group, sorted by name.
	ListClustersByResourceGroup(ctx context.Context, sub, rg string) ([]Cluster, error)
	// ListClustersBySubscription returns every cluster in the subscription, sorted by name.
	ListClustersBySubscription(ctx context.Context, sub string) ([]Cluster, error)
	// CreateOrUpdateDatabase creates a new database or updates an existing one under its parent cluster.
	// The parent cluster must exist: otherwise it returns a NotFound error. The
	// computed keys, provisioningState and resourceState are minted once at create
	// and preserved across updates. It returns the stored database and whether it
	// was newly created.
	CreateOrUpdateDatabase(
		ctx context.Context, sub, rg, cluster, name string, in *DatabaseInput,
	) (Database, bool, error)
	// GetDatabase returns the database, or a NotFound error.
	GetDatabase(ctx context.Context, sub, rg, cluster, name string) (Database, error)
	// DeleteDatabase removes the database, reporting whether it existed.
	DeleteDatabase(ctx context.Context, sub, rg, cluster, name string) (bool, error)
	// ListDatabasesByCluster returns every database under the cluster, sorted by name.
	ListDatabasesByCluster(ctx context.Context, sub, rg, cluster string) ([]Database, error)
}

// Sku is the pricing tier of a redisEnterprise cluster. Name encodes the tier and
// size (e.g. Enterprise_E10, EnterpriseFlash_F300); Capacity is the unit count
// (the "-N" suffix of Terraform's sku_name).
type Sku struct {
	Name     string `json:"name"`
	Capacity *int   `json:"capacity,omitempty"`
}

// UserAssignedValue is the pair of ids Azure mints for a user-assigned identity
// once it is attached to a resource.
type UserAssignedValue struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// Identity is a managed identity attached to a redisEnterprise cluster. Type is
// one of SystemAssigned, UserAssigned or "SystemAssigned,UserAssigned".
// PrincipalID and TenantID are populated only for a system-assigned identity.
type Identity struct {
	Type         string                       `json:"type"`
	PrincipalID  string                       `json:"principalId,omitempty"`
	TenantID     string                       `json:"tenantId,omitempty"`
	UserAssigned map[string]UserAssignedValue `json:"userAssignedIdentities,omitempty"`
}

// Cluster is a stored Microsoft.Cache/redisEnterprise resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed fields are
// minted at create and never regenerated on a read.
type Cluster struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`
	Zones         []string          `json:"zones,omitempty"`
	Identity      *Identity         `json:"identity,omitempty"`

	MinimumTLSVersion string `json:"minimumTlsVersion,omitempty"`

	// Computed, stable fields.
	HostName          string `json:"hostName"`
	ProvisioningState string `json:"provisioningState"`
	ResourceState     string `json:"resourceState"`
	RedisVersion      string `json:"redisVersion"`
}

// Module is one Redis module loaded into a database (e.g. RediSearch, RedisBloom).
// Name and Args round-trip verbatim; Version is minted by the service.
type Module struct {
	Name    string `json:"name"`
	Args    string `json:"args"`
	Version string `json:"version"`
}

// Database is a stored Microsoft.Cache/redisEnterprise/databases child resource.
// It is keyed under its parent cluster; deleting the cluster cascades to it.
type Database struct {
	Subscription  string `json:"subscription"`
	ResourceGroup string `json:"resourceGroup"`
	ClusterName   string `json:"clusterName"`
	Name          string `json:"name"`

	ClientProtocol   string   `json:"clientProtocol"`
	ClusteringPolicy string   `json:"clusteringPolicy"`
	EvictionPolicy   string   `json:"evictionPolicy"`
	Port             *int     `json:"port,omitempty"`
	Modules          []Module `json:"modules,omitempty"`
	GroupNickname    string   `json:"groupNickname,omitempty"`

	// Computed, stable fields.
	ProvisioningState string `json:"provisioningState"`
	ResourceState     string `json:"resourceState"`
	PrimaryKey        string `json:"primaryKey"`
	SecondaryKey      string `json:"secondaryKey"`
}

// ARMID returns the fully-qualified ARM resource id of the cluster.
func (c *Cluster) ARMID() string {
	return idgen.AzureID(c.Subscription, c.ResourceGroup, ProviderNamespace, ClusterType, c.Name)
}

// ARMID returns the fully-qualified ARM resource id of the database, nested under
// its parent cluster.
func (d *Database) ARMID() string {
	return idgen.AzureID(d.Subscription, d.ResourceGroup, ProviderNamespace, ClusterType, d.ClusterName) +
		"/" + DatabaseType + "/" + d.Name
}

// ClusterWriteMode distinguishes ARM writes from partial Go upserts.
type ClusterWriteMode uint8

const (
	// ClusterMerge preserves omitted fields and allows creation for existing Go callers.
	ClusterMerge ClusterWriteMode = iota
	// ClusterReplace implements PUT, resetting omitted fields.
	ClusterReplace
	// ClusterPatch merges supplied fields only on an existing cluster.
	ClusterPatch
)

// ClusterInput carries the mutable fields of a cluster create/update request.
type ClusterInput struct {
	Tags              map[string]string
	Sku               *Sku
	Zones             []string
	Identity          *Identity
	MinimumTLSVersion *string
	Mode              ClusterWriteMode
}

// DatabaseInput carries the mutable fields of a database create/update request.
type DatabaseInput struct {
	ClientProtocol   *string
	ClusteringPolicy *string
	EvictionPolicy   *string
	Port             *int
	Modules          []Module
	GroupNickname    *string
}
