package driver

import (
	"context"
	"time"
)

// Clusters manages Kusto clusters.
type Clusters interface {
	// CreateOrUpdateCluster creates a cluster, or replaces the settings of an
	// existing one and keeps its databases and run state. A cluster name is
	// taken once per location (AlreadyExists), and the location of an existing
	// cluster cannot change (FailedPrecondition).
	CreateOrUpdateCluster(ctx context.Context, ref ClusterRef, in ClusterInput) (cluster *Cluster, created bool, err error)
	// UpdateCluster replaces the settings in given and keeps the others.
	UpdateCluster(ctx context.Context, ref ClusterRef, in ClusterInput) (*Cluster, error)
	// GetCluster returns one cluster.
	GetCluster(ctx context.Context, ref ClusterRef) (*Cluster, error)
	// ListClusters returns the clusters of a subscription, or of one resource
	// group when resourceGroup is set.
	ListClusters(ctx context.Context, subscription, resourceGroup string) ([]Cluster, error)
	// DeleteCluster deletes a cluster with its databases.
	DeleteCluster(ctx context.Context, ref ClusterRef) (existed bool, err error)
	// StartCluster sets a cluster to Running.
	StartCluster(ctx context.Context, ref ClusterRef) error
	// StopCluster sets a cluster to Stopped.
	StopCluster(ctx context.Context, ref ClusterRef) error
	// CheckClusterName reports whether a new cluster in location can take name.
	CheckClusterName(ctx context.Context, location, name string) (NameCheck, error)
}

// NameCheck answers whether a new resource can take a name. Reason and Message
// are empty when it can.
type NameCheck struct {
	Available bool
	Reason    string
	Message   string
}

// Run states of a cluster.
const (
	StateRunning = "Running"
	StateStopped = "Stopped"
)

// ClusterRef names a cluster in its resource group.
type ClusterRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// ClusterInput is the settable part of a cluster. A create gives an empty
// field its default; an update leaves it unchanged.
type ClusterInput struct {
	Location string
	Tags     map[string]string
	Zones    []string
	SKU      *SKU
	Settings ClusterSettings
}

// ClusterSettings are the settable cluster properties. In a stored cluster
// every field is set.
type ClusterSettings struct {
	EngineType             string `json:"engineType"`
	PublicNetworkAccess    string `json:"publicNetworkAccess"`
	PublicIPType           string `json:"publicIPType"`
	RestrictOutbound       string `json:"restrictOutboundNetworkAccess"`
	EnableStreamingIngest  *bool  `json:"enableStreamingIngest"`
	EnableDiskEncryption   *bool  `json:"enableDiskEncryption"`
	EnableDoubleEncryption *bool  `json:"enableDoubleEncryption"`
	EnablePurge            *bool  `json:"enablePurge"`
	EnableAutoStop         *bool  `json:"enableAutoStop"`
}

// SKU is the size of a cluster. Capacity is the instance count, nil when the
// caller gave none.
type SKU struct {
	Name     string `json:"name"`
	Tier     string `json:"tier"`
	Capacity *int32 `json:"capacity,omitempty"`
}

// Cluster is a Kusto cluster.
type Cluster struct {
	Subscription     string            `json:"subscription"`
	ResourceGroup    string            `json:"resourceGroup"`
	Name             string            `json:"name"`
	Location         string            `json:"location"`
	Tags             map[string]string `json:"tags,omitempty"`
	Zones            []string          `json:"zones,omitempty"`
	SKU              SKU               `json:"sku"`
	Settings         ClusterSettings   `json:"settings"`
	State            string            `json:"state"`
	URI              string            `json:"uri"`
	DataIngestionURI string            `json:"dataIngestionUri"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`
}
