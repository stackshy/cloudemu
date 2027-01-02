// Package driver defines the contract for Azure IoT Hub
// (Microsoft.Devices/IotHubs): hubs, their shared access policies and the
// consumer groups of the built-in event hub endpoint.
//
// IoT Hub is Azure-only, so AWS and GCP have no counterpart. The contract is
// the ARM control plane, not the device registry or the telemetry. A get, a
// create or a list under a missing hub returns NotFound. A delete reports
// whether the resource existed, because ARM answers the delete of an absent
// resource with success.
package driver

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// ProviderNamespace is the ARM provider namespace.
	ProviderNamespace = "Microsoft.Devices"
	// HubType is the ARM IoT Hub resource type segment.
	HubType = "IotHubs"
)

// IoTHubs manages the hubs, their keys and their consumer groups.
//
//cloudemu:primary
type IoTHubs interface {
	// CreateOrUpdateHub creates a new hub or updates an existing one.
	// Computed fields (hostName, provisioningState, state, keys, event-hub
	// endpoint) are minted once at create and preserved across updates. The etag
	// rotates on every update, and a non-empty If-Match must match the stored
	// etag (or "*" for an existing hub). Location is immutable: another location
	// than the stored one returns ErrLocationMismatch. A hub name is globally
	// unique in real Azure, so a create under a different group with a name
	// already in use elsewhere is rejected with a conflict. It returns the stored
	// hub and whether it was newly created.
	CreateOrUpdateHub(
		ctx context.Context, sub, rg, name, location string, in *HubInput,
	) (Hub, bool, error)
	// CheckNameAvailability reports whether a new hub can take the name, over all subscriptions.
	CheckNameAvailability(ctx context.Context, name string) (NameAvailability, error)
	// GetHub returns the hub, or a NotFound error.
	GetHub(ctx context.Context, sub, rg, name string) (Hub, error)
	// DeleteHub removes the hub and cascades to every consumer group under it, reporting whether the hub existed.
	DeleteHub(ctx context.Context, sub, rg, name string) (bool, error)
	// ListHubsByResourceGroup returns every hub in the group, sorted by name.
	ListHubsByResourceGroup(ctx context.Context, sub, rg string) ([]Hub, error)
	// ListHubsBySubscription returns every hub in the subscription, sorted by name.
	ListHubsBySubscription(ctx context.Context, sub string) ([]Hub, error)
	// ListKeys returns every shared-access policy of a hub with its stable keys.
	ListKeys(ctx context.Context, sub, rg, name string) ([]SharedAccessPolicy, error)
	// GetKeysForKeyName returns a single shared-access policy by key name.
	GetKeysForKeyName(ctx context.Context, sub, rg, name, keyName string) (SharedAccessPolicy, error)
	// CreateOrUpdateConsumerGroup creates a consumer group under a hub.
	// The parent hub must exist: otherwise it returns a NotFound error. The etag
	// is minted once at create and preserved. It returns the stored consumer group
	// and whether it was newly created.
	CreateOrUpdateConsumerGroup(ctx context.Context, sub, rg, hub, name string) (ConsumerGroup, bool, error)
	// GetConsumerGroup returns the named consumer group, or a NotFound error.
	GetConsumerGroup(ctx context.Context, sub, rg, hub, name string) (ConsumerGroup, error)
	// DeleteConsumerGroup removes the named consumer group, reporting whether it existed.
	DeleteConsumerGroup(ctx context.Context, sub, rg, hub, name string) (bool, error)
	// ListConsumerGroups returns every consumer group under a hub, sorted by name.
	// The parent hub must exist: otherwise it returns a NotFound error.
	ListConsumerGroups(ctx context.Context, sub, rg, hub string) ([]ConsumerGroup, error)
}

// NameAvailability is the answer of CheckNameAvailability. Reason and Message
// are set when the name cannot be used.
type NameAvailability struct {
	Available bool
	Reason    string
	Message   string
}

// Sku is the hub's billing SKU: name (F1/B1/S1/S2/S3), computed tier and unit
// capacity.
type Sku struct {
	Name     string `json:"name"`
	Tier     string `json:"tier"`
	Capacity int64  `json:"capacity"`
}

// SharedAccessPolicy is one shared-access (SAS) authorization rule. The
// primary/secondary keys are minted once at create and stay byte-stable.
type SharedAccessPolicy struct {
	KeyName      string `json:"keyName"`
	PrimaryKey   string `json:"primaryKey"`
	SecondaryKey string `json:"secondaryKey"`
	Rights       string `json:"rights"`
}

// EventHubEndpoint is the built-in Event Hub-compatible ("events") endpoint. Its
// endpoint / path / partitionIds are computed once and stable.
type EventHubEndpoint struct {
	RetentionTimeInDays int64    `json:"retentionTimeInDays"`
	PartitionCount      int64    `json:"partitionCount"`
	PartitionIDs        []string `json:"partitionIds"`
	Path                string   `json:"path"`
	Endpoint            string   `json:"endpoint"`
}

// Hub is a stored Microsoft.Devices/IotHubs resource. Subscription, ResourceGroup
// and Name preserve the caller's casing; the computed fields are minted at create
// and never regenerated on a read.
type Hub struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Name          string            `json:"name"`
	Location      string            `json:"location"`
	Tags          map[string]string `json:"tags,omitempty"`
	Sku           Sku               `json:"sku"`

	// Input passthrough fields. Pointers round-trip an explicit false/zero.
	MinTLSVersion                 string          `json:"minTlsVersion,omitempty"`
	PublicNetworkAccess           string          `json:"publicNetworkAccess,omitempty"`
	DisableLocalAuth              *bool           `json:"disableLocalAuth,omitempty"`
	EnableFileUploadNotifications *bool           `json:"enableFileUploadNotifications,omitempty"`
	Routing                       json.RawMessage `json:"routing,omitempty"`

	// Computed, stable fields.
	ProvisioningState string               `json:"provisioningState"`
	State             string               `json:"state"`
	HostName          string               `json:"hostName"`
	Etag              string               `json:"etag"`
	Features          string               `json:"features"`
	Policies          []SharedAccessPolicy `json:"policies"`
	Events            EventHubEndpoint     `json:"events"`
}

// ARMID returns the fully-qualified ARM resource id of the hub.
func (h *Hub) ARMID() string {
	return idgen.AzureID(h.Subscription, h.ResourceGroup, ProviderNamespace, HubType, h.Name)
}

// ErrLocationMismatch marks a write that names another location than the one the
// hub was created in.
var ErrLocationMismatch = errors.New("iot hub exists in another location")

// HubInput carries the mutable fields of a hub create/update request. Pointer
// fields distinguish "not supplied" (nil, preserve existing) from an explicit
// value, so a PATCH overlays only what it names while a create seeds defaults.
type HubInput struct {
	Tags                          map[string]string
	SkuName                       *string
	SkuCapacity                   *int64
	PartitionCount                *int64
	RetentionTimeInDays           *int64
	Features                      *string
	MinTLSVersion                 *string
	PublicNetworkAccess           *string
	DisableLocalAuth              *bool
	EnableFileUploadNotifications *bool
	Routing                       json.RawMessage
	// Policies, when non-nil, adds/overrides caller-supplied authorization
	// policies on top of the seeded defaults.
	Policies []SharedAccessPolicy
	// IfMatch is the optional HTTP If-Match precondition header value for
	// optimistic concurrency checks on update/create.
	IfMatch string
}
