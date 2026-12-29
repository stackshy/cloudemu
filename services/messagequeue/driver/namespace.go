package driver

import (
	"context"
	"encoding/json"
	"time"
)

// AzureNamespaceRef names a Service Bus namespace in its ARM scope. Namespace
// names are global DNS labels, so a ref whose scope does not own the name
// finds nothing.
type AzureNamespaceRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// AzureNamespaceSKU is a namespace's pricing tier. Capacity (messaging units)
// applies only to Premium.
type AzureNamespaceSKU struct {
	Name     string
	Tier     string
	Capacity *int
}

// AzureNamespaceSettings are the writable namespace properties beyond SKU and
// tags. A nil or empty field is one the caller left out.
type AzureNamespaceSettings struct {
	MinimumTLSVersion          string
	PublicNetworkAccess        string
	DisableLocalAuth           *bool
	ZoneRedundant              *bool
	PremiumMessagingPartitions *int
}

// AzureNamespaceInput is what a caller sends to create or update a namespace.
// An update keeps what the input leaves out.
type AzureNamespaceInput struct {
	Location string
	Tags     map[string]string
	SKU      *AzureNamespaceSKU
	Settings AzureNamespaceSettings
}

// AzureNamespace is a Service Bus namespace with its defaults filled in.
type AzureNamespace struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	SKU           AzureNamespaceSKU
	Settings      AzureNamespaceSettings
	// NetworkRuleSet is nil until one is first written: the namespace then has
	// the service default, which allows everything.
	NetworkRuleSet *AzureNetworkRuleSet
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// AzureNameAvailability answers whether a namespace name can be created.
type AzureNameAvailability struct {
	Available bool
	Reason    string
	Message   string
}

// AzureNetworkRuleSet is a namespace's networkRuleSets/default singleton.
type AzureNetworkRuleSet struct {
	DefaultAction               string
	PublicNetworkAccess         string
	TrustedServiceAccessEnabled bool
	VirtualNetworkRules         []json.RawMessage
	IPRules                     []AzureNetworkIPRule
}

// AzureNetworkIPRule is one IP rule of a namespace network rule set.
type AzureNetworkIPRule struct {
	IPMask string
	Action string
}

// AzureNamespaces is the optional Azure Service Bus namespace surface, found
// by type assertion on a MessageQueue. Namespaces own queues, topics and
// authorization rules; deleting one deletes them and their messages.
type AzureNamespaces interface {
	// PutNamespace creates or replaces a namespace. A new one gets the
	// RootManageSharedAccessKey authorization rule.
	PutNamespace(ctx context.Context, ref AzureNamespaceRef, in *AzureNamespaceInput) (ns *AzureNamespace, created bool, err error)
	UpdateNamespace(ctx context.Context, ref AzureNamespaceRef, in *AzureNamespaceInput) (*AzureNamespace, error)
	GetNamespace(ctx context.Context, ref AzureNamespaceRef) (*AzureNamespace, error)
	// ListNamespaces lists a subscription's namespaces by name, or one resource
	// group's when resourceGroup is set.
	ListNamespaces(ctx context.Context, subscription, resourceGroup string) ([]AzureNamespace, error)
	// DeleteNamespace reports whether the namespace existed.
	DeleteNamespace(ctx context.Context, ref AzureNamespaceRef) (existed bool, err error)
	CheckNamespaceName(ctx context.Context, name string) (*AzureNameAvailability, error)
	SetNetworkRuleSet(ctx context.Context, ref AzureNamespaceRef, rules *AzureNetworkRuleSet) (*AzureNamespace, error)
	// CheckDisasterRecoveryConfig reports whether the namespace has the geo-DR
	// pairing: none is modeled, so it answers NotFound.
	CheckDisasterRecoveryConfig(ctx context.Context, ref AzureNamespaceRef, name string) error
}

// AzureContentType returns the content type of a received Service Bus message:
// the one its sender set, or the one Azure answers without it.
func AzureContentType(msg *Message) string {
	if ct := msg.SystemProperties["ContentType"]; ct != "" {
		return ct
	}

	return "application/octet-stream"
}
