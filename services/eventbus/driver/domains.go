package driver

import "context"

// EventGridRef names an Azure Event Grid resource in its resource group.
type EventGridRef struct {
	Subscription  string
	ResourceGroup string
	Name          string
}

// EventGridDomains manages Azure Event Grid domains and their topics. Domains
// are an Azure-only concept, consumed through an optional interface, not the
// portable driver.
//
// A read or an update of an absent domain returns NotFound. A delete reports
// whether the resource existed, because ARM answers the delete of an absent
// resource with success.
type EventGridDomains interface {
	// CreateOrUpdateDomain creates or replaces a domain.
	CreateOrUpdateDomain(ctx context.Context, ref EventGridRef, in EventGridDomainInput) (*EventGridDomain, error)
	// UpdateDomain changes only the fields the input sets.
	UpdateDomain(ctx context.Context, ref EventGridRef, in EventGridDomainInput) (*EventGridDomain, error)
	// GetDomain returns one domain.
	GetDomain(ctx context.Context, ref EventGridRef) (*EventGridDomain, error)
	// DeleteDomain deletes a domain with its topics.
	DeleteDomain(ctx context.Context, ref EventGridRef) (existed bool, err error)
	// ListDomains returns a resource group's domains, or a subscription's when
	// resourceGroup is empty, ordered by name.
	ListDomains(ctx context.Context, subscription, resourceGroup string) ([]EventGridDomain, error)
	// DomainKeys returns the shared access keys of a domain.
	DomainKeys(ctx context.Context, ref EventGridRef) (*EventGridKeys, error)
	// RegenerateDomainKey rotates key1 or key2 and returns both keys.
	RegenerateDomainKey(ctx context.Context, ref EventGridRef, keyName string) (*EventGridKeys, error)

	// PutDomainTopic makes sure the domain has a topic of that name.
	PutDomainTopic(ctx context.Context, domain EventGridRef, topic string) error
	// GetDomainTopic returns NotFound when the domain or its topic is absent.
	GetDomainTopic(ctx context.Context, domain EventGridRef, topic string) error
	// DeleteDomainTopic deletes a topic of a domain.
	DeleteDomainTopic(ctx context.Context, domain EventGridRef, topic string) (existed bool, err error)
	// ListDomainTopics returns the names of a domain's topics in order.
	ListDomainTopics(ctx context.Context, domain EventGridRef) ([]string, error)
}

// EventGridDomainInput is the settable part of a domain. InputSchema
// counts only at creation, and an empty PublicNetworkAccess keeps the current
// setting. UpdateDomain ignores Location, and keeps the tags when Tags is nil.
type EventGridDomainInput struct {
	Location            string
	Tags                map[string]string
	InputSchema         string
	PublicNetworkAccess string
}

// EventGridDomain is an Azure Event Grid domain.
type EventGridDomain struct {
	Subscription        string            `json:"subscription"`
	ResourceGroup       string            `json:"resourceGroup"`
	Name                string            `json:"name"`
	Location            string            `json:"location"`
	Tags                map[string]string `json:"tags,omitempty"`
	InputSchema         string            `json:"inputSchema"`
	PublicNetworkAccess string            `json:"publicNetworkAccess"`
}
