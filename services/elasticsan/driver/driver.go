// Package driver defines the contract for Azure Elastic SAN
// (Microsoft.ElasticSan/elasticSans): the ARM control plane of the SANs.
//
// Elastic SAN is Azure-only, so AWS and GCP have no counterpart. A get of a
// missing SAN returns NotFound. A delete reports whether it existed, because
// ARM answers the delete of an absent resource with success.
package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.ElasticSan"
	// ResourceType is the ARM resource type segment.
	ResourceType = "elasticSans"
)

// ElasticSans manages the Elastic SANs.
//
//cloudemu:primary
type ElasticSans interface {
	// CreateOrUpdate creates a new Elastic SAN or updates an existing one.
	// The computed total_* fields are recomputed from the (possibly updated) base
	// and extended sizes so they stay consistent with what real Azure reports.
	// Location is immutable and preserved on update. It returns the stored
	// resource and whether it was newly created.
	CreateOrUpdate(
		ctx context.Context, sub, rg, name, location string, in *Input,
	) (ElasticSan, bool, error)
	// Get returns the resource, or a NotFound error.
	Get(ctx context.Context, sub, rg, name string) (ElasticSan, error)
	// Delete removes the resource, reporting whether it existed.
	Delete(ctx context.Context, sub, rg, name string) (bool, error)
	// ListByResourceGroup returns every resource in the group, sorted by name.
	ListByResourceGroup(ctx context.Context, sub, rg string) ([]ElasticSan, error)
	// ListBySubscription returns every resource in the subscription, sorted by name.
	ListBySubscription(ctx context.Context, sub string) ([]ElasticSan, error)
	// PurgeResourceGroup deletes every Elastic SAN under sub/rg, so a resource-group delete cascades into its Elastic SANs.
	PurgeResourceGroup(ctx context.Context, sub, rg string) error
}

// Sku is the pricing tier of an Elastic SAN. Name is required (Premium_LRS or
// Premium_ZRS); Tier defaults to Premium and is echoed back to match real Azure.
type Sku struct {
	Name string `json:"name"`
	Tier string `json:"tier,omitempty"`
}

// ElasticSan is a stored Microsoft.ElasticSan/elasticSans resource. Subscription,
// ResourceGroup and Name preserve the caller's casing; the computed total_*
// fields are minted from the sizes at create/update and never regenerated on a
// read.
type ElasticSan struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Sku           *Sku              `json:"sku,omitempty"`
	Zones         []string          `json:"zones,omitempty"`

	// Writable properties.
	BaseSizeTiB         int64  `json:"baseSizeTiB"`
	ExtendedSizeTiB     int64  `json:"extendedCapacitySizeTiB"`
	PublicNetworkAccess string `json:"publicNetworkAccess"`

	// Computed, stable fields: derived from the sizes and sku.
	ProvisioningState  string `json:"provisioningState"`
	TotalIops          int64  `json:"totalIops"`
	TotalMBps          int64  `json:"totalMBps"`
	TotalSizeTiB       int64  `json:"totalSizeTiB"`
	TotalVolumeSizeGiB int64  `json:"totalVolumeSizeGiB"`
	VolumeGroupCount   int64  `json:"volumeGroupCount"`
}

// ARMID returns the fully-qualified ARM resource id.
func (s *ElasticSan) ARMID() string {
	return idgen.AzureID(s.Subscription, s.ResourceGroup, ProviderNamespace, ResourceType, s.Name)
}

// Input carries the mutable fields of a create/update request. The pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names.
type Input struct {
	Tags                map[string]string
	Sku                 *Sku
	Zones               []string
	BaseSizeTiB         *int64
	ExtendedSizeTiB     *int64
	PublicNetworkAccess *string
}
