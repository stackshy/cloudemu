// Package driver is the interface of the Google Cloud Filestore instance
// control plane (file.googleapis.com/v1). Only the GCP provider implements it.
// The NFS data plane, backups, snapshots and multishares are not modeled.
package driver

import (
	"context"
	"time"
)

// OperationService is the Service of a Filestore operation record.
const OperationService = "file"

// StateReady is the state of an instance that serves its file shares.
const StateReady = "READY"

// Service tiers. A create names one of them.
const (
	TierStandard     = "STANDARD"
	TierPremium      = "PREMIUM"
	TierBasicHDD     = "BASIC_HDD"
	TierBasicSSD     = "BASIC_SSD"
	TierHighScaleSSD = "HIGH_SCALE_SSD"
	TierEnterprise   = "ENTERPRISE"
	TierZonal        = "ZONAL"
	TierRegional     = "REGIONAL"
)

// Values the service fills in for a field the caller leaves empty.
const (
	DefaultConnectMode = "DIRECT_PEERING"
	DefaultAccessMode  = "READ_WRITE"
	DefaultSquashMode  = "NO_ROOT_SQUASH"
	DefaultAddressMode = "MODE_IPV4"
)

// Instance is one Filestore instance.
type Instance struct {
	// Name is projects/{p}/locations/{l}/instances/{i}.
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Tier        string            `json:"tier"`
	State       string            `json:"state"`
	CreateTime  time.Time         `json:"createTime"`
	Labels      map[string]string `json:"labels,omitempty"`
	FileShares  []FileShare       `json:"fileShares,omitempty"`
	Networks    []Network         `json:"networks,omitempty"`
	Etag        string            `json:"etag,omitempty"`
	KMSKeyName  string            `json:"kmsKeyName,omitempty"`
}

// FileShare is one file share of an instance.
type FileShare struct {
	Name             string      `json:"name"`
	CapacityGb       int64       `json:"capacityGb"`
	SourceBackup     string      `json:"sourceBackup,omitempty"`
	NFSExportOptions []NFSExport `json:"nfsExportOptions,omitempty"`
}

// NFSExport is one NFS export option of a file share.
type NFSExport struct {
	IPRanges   []string `json:"ipRanges,omitempty"`
	Network    string   `json:"network,omitempty"`
	AccessMode string   `json:"accessMode"`
	SquashMode string   `json:"squashMode"`
	AnonUID    int64    `json:"anonUid,omitempty"`
	AnonGID    int64    `json:"anonGid,omitempty"`
}

// Network is one network an instance is attached to. IPAddresses is
// output-only on create.
type Network struct {
	Network         string   `json:"network"`
	Modes           []string `json:"modes,omitempty"`
	ReservedIPRange string   `json:"reservedIpRange,omitempty"`
	IPAddresses     []string `json:"ipAddresses,omitempty"`
	ConnectMode     string   `json:"connectMode,omitempty"`
}

// InstanceConfig is what a create sets. Name and Tier are required.
type InstanceConfig struct {
	Name        string
	Description string
	Tier        string
	Labels      map[string]string
	FileShares  []FileShare
	Networks    []Network
	Etag        string
	KMSKeyName  string
}

// InstancePatch holds the masked fields of an update. A false Set field
// leaves its value as it is.
type InstancePatch struct {
	Description    string
	Labels         map[string]string
	FileShares     []FileShare
	SetDescription bool
	SetLabels      bool
	SetFileShares  bool
}

// RestoreConfig names the instance and the file share a backup is restored to.
type RestoreConfig struct {
	Name         string
	FileShare    string
	SourceBackup string
}

// Filestore is the instance control plane. Instances are addressed by full
// resource name, and a parent is projects/{p}/locations/{l}.
//
//cloudemu:primary
type Filestore interface {
	// CreateInstance stores a READY instance with its create time and addresses.
	CreateInstance(ctx context.Context, cfg *InstanceConfig) (*Instance, error)
	GetInstance(ctx context.Context, name string) (*Instance, error)
	// ListInstances returns the instances of parent by name.
	ListInstances(ctx context.Context, parent string) ([]Instance, error)
	UpdateInstance(ctx context.Context, name string, patch *InstancePatch) (*Instance, error)
	DeleteInstance(ctx context.Context, name string) error
	// RestoreInstance records the backup as the source of the file share. The
	// backup is not looked up, because backups are not modeled.
	RestoreInstance(ctx context.Context, cfg RestoreConfig) (*Instance, error)

	// Owns reports whether the instance exists. Memorystore, Data Fusion and
	// Secure Source Manager use the same paths, so the handler claims an
	// instance request only for its own.
	Owns(name string) bool
	// OwnsAnyIn reports whether parent holds an instance, so the handler claims
	// a list only when it has something to return.
	OwnsAnyIn(parent string) bool
}
