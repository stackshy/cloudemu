package driver

import (
	"context"
	"encoding/json"
	"time"
)

// Namespaces manages the namespaces and their network rule sets.
type Namespaces interface {
	// CreateOrUpdateNamespace creates or replaces a namespace; created is false on a replace.
	// A new namespace gets the RootManageSharedAccessKey rule. A name another
	// resource group or subscription owns returns AlreadyExists.
	CreateOrUpdateNamespace(ctx context.Context, ref NamespaceRef, in NamespaceInput) (ns *Namespace, created bool, err error)
	// UpdateNamespace changes only the fields the input sets.
	UpdateNamespace(ctx context.Context, ref NamespaceRef, in NamespaceInput) (*Namespace, error)
	// GetNamespace returns one namespace.
	GetNamespace(ctx context.Context, ref NamespaceRef) (*Namespace, error)
	// DeleteNamespace deletes a namespace with everything in it.
	DeleteNamespace(ctx context.Context, ref NamespaceRef) (existed bool, err error)
	// ListNamespaces returns a resource group's namespaces, or a subscription's when resourceGroup is empty.
	ListNamespaces(ctx context.Context, subscription, resourceGroup string) ([]Namespace, error)
	// CheckNamespaceName reports whether a namespace name is free. Names are global.
	CheckNamespaceName(ctx context.Context, name string) (available bool, err error)
	// PutNetworkRuleSet replaces the network rule set of a namespace.
	PutNetworkRuleSet(ctx context.Context, ref NamespaceRef, in *NetworkRuleSet) (*NetworkRuleSet, error)
	// GetNetworkRuleSet returns the network rule set of a namespace.
	// Until it is first written it allows everything.
	GetNetworkRuleSet(ctx context.Context, ref NamespaceRef) (*NetworkRuleSet, error)
	// PurgeResourceGroup deletes every namespace of a resource group.
	PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error
}

// NamespaceRef names a namespace in its resource group.
type NamespaceRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// NamespaceInput is the settable part of a namespace. A create gives a nil
// field its default; an update leaves it unchanged.
type NamespaceInput struct {
	Location string
	Tags     map[string]string
	SKU      *SKU
	Settings NamespaceSettings
}

// NamespaceSettings holds the optional properties of a namespace.
type NamespaceSettings struct {
	IsAutoInflateEnabled   *bool  `json:"isAutoInflateEnabled,omitempty"`
	MaximumThroughputUnits *int32 `json:"maximumThroughputUnits,omitempty"`
	KafkaEnabled           *bool  `json:"kafkaEnabled,omitempty"`
	ZoneRedundant          *bool  `json:"zoneRedundant,omitempty"`
	DisableLocalAuth       *bool  `json:"disableLocalAuth,omitempty"`
}

// SKU is the pricing tier of a namespace.
type SKU struct {
	Name     string `json:"name"`
	Tier     string `json:"tier"`
	Capacity *int32 `json:"capacity,omitempty"`
}

// Namespace is an Event Hubs namespace.
type Namespace struct {
	Subscription       string            `json:"subscription"`
	ResourceGroup      string            `json:"resourceGroup"`
	Name               string            `json:"name"`
	Location           string            `json:"location"`
	Tags               map[string]string `json:"tags,omitempty"`
	SKU                SKU               `json:"sku"`
	Settings           NamespaceSettings `json:"settings"`
	ProvisioningState  string            `json:"provisioningState"`
	Status             string            `json:"status"`
	ServiceBusEndpoint string            `json:"serviceBusEndpoint"`
	MetricID           string            `json:"metricId"`
	CreatedAt          time.Time         `json:"createdAt"`
	UpdatedAt          time.Time         `json:"updatedAt"`
}

// NetworkRuleSet is the one network rule set of a namespace.
type NetworkRuleSet struct {
	// Location is the namespace's; it is set on read only.
	Location                    string            `json:"-"`
	DefaultAction               string            `json:"defaultAction"`
	PublicNetworkAccess         string            `json:"publicNetworkAccess"`
	TrustedServiceAccessEnabled bool              `json:"trustedServiceAccessEnabled"`
	VirtualNetworkRules         []json.RawMessage `json:"virtualNetworkRules"`
	IPRules                     []IPRule          `json:"ipRules"`
}

// IPRule is one IP rule of a network rule set.
type IPRule struct {
	IPMask string `json:"ipMask"`
	Action string `json:"action"`
}
