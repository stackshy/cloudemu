// Package driver defines the interface of the GCP Kubernetes Engine service.
package driver

import (
	"context"
	"encoding/json"
	"time"
)

// GKE is the Kubernetes Engine API: clusters, node pools and the operations
// their changes return.
//
//cloudemu:primary
type GKE interface {
	CreateCluster(ctx context.Context, input *CreateClusterInput) (*Cluster, *Operation, error)
	GetCluster(ctx context.Context, location, name string) (*Cluster, error)
	UpdateCluster(ctx context.Context, location, name string, req *UpdateClusterInput) (*Operation, error)
	DeleteCluster(ctx context.Context, location, name string) (*Operation, error)
	Endpoint(location, name string) string
	ClusterCA() string

	SetAddons(ctx context.Context, location, name string, addons map[string]json.RawMessage) (*Operation, error)
	SetClusterLogging(ctx context.Context, location, name, service string) (*Operation, error)
	SetClusterMonitoring(ctx context.Context, location, name, service string) (*Operation, error)
	SetLegacyAbac(ctx context.Context, location, name string, enabled bool) (*Operation, error)
	SetLocations(ctx context.Context, location, name string, locations []string) (*Operation, error)
	SetMaintenancePolicy(ctx context.Context, location, name string, policy json.RawMessage) (*Operation, error)
	SetMasterAuth(ctx context.Context, location, name, username string) (*Operation, error)
	SetNetworkPolicy(ctx context.Context, location, name string, np NetworkPolicy) (*Operation, error)
	SetResourceLabels(ctx context.Context, location, name string, labels map[string]string, fingerprint string) (*Operation, error)
	StartIPRotation(ctx context.Context, location, name string) (*Operation, error)
	CompleteIPRotation(ctx context.Context, location, name string) (*Operation, error)
	UpdateMaster(ctx context.Context, location, name, version string) (*Operation, error)

	CreateNodePool(ctx context.Context, location, clusterName string, spec *NodePoolSpec) (*NodePool, *Operation, error)
	GetNodePool(ctx context.Context, location, clusterName, name string) (*NodePool, error)
	ListNodePools(ctx context.Context, location, clusterName string) ([]NodePool, error)
	UpdateNodePool(ctx context.Context, location, clusterName, name string, input *UpdateNodePoolInput) (*Operation, error)
	DeleteNodePool(ctx context.Context, location, clusterName, name string) (*Operation, error)
	RollbackNodePool(ctx context.Context, location, clusterName, name string) (*Operation, error)
	SetNodePoolAutoscaling(
		ctx context.Context, location, clusterName, name string, on bool, minNodes, maxNodes int64,
	) (*Operation, error)
	SetNodePoolManagement(
		ctx context.Context, location, clusterName, name string, autoUpgrade, autoRepair bool,
	) (*Operation, error)
	SetNodePoolSize(ctx context.Context, location, clusterName, name string, count int64) (*Operation, error)

	GetOperation(ctx context.Context, location, name string) (*Operation, error)
	ListOperations(ctx context.Context, location string) ([]Operation, error)
	CancelOperation(ctx context.Context, location, name string) error
	ListClusters(ctx context.Context, location string) ([]Cluster, error)

	// Route probes: they pick the service that answers a shared path.
	HasOperation(ctx context.Context, name string) bool
	HasClusters(location string) bool
	OwnsCluster(location, name string) bool
	HasClusterNamed(name string) bool
}

// Operation tracks GKE long-running operations. The mock completes every
// operation immediately (status=DONE) so SDK pollers terminate on the first
// poll.
type Operation struct {
	Name          string
	Location      string
	OperationType string
	Status        string
	TargetLink    string
	StartTime     time.Time
	EndTime       time.Time
}
