package eventgrid

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.EventGrid = (*Mock)(nil)

// defaultLocation is the location of a domain or system topic created without
// one.
const defaultLocation = "global"

// domainData is a stored domain with its keys and topics. A domain topic has
// no settings, so its name is all there is to keep.
type domainData struct {
	Domain driver.EventGridDomain `json:"domain"`
	Key1   string                 `json:"key1"`
	Key2   string                 `json:"key2"`
	Topics map[string]struct{}    `json:"topics,omitempty"`
}

func refKey(ref driver.EventGridRef) string {
	return namespaceKey(ref.Subscription, ref.ResourceGroup, ref.Name)
}

// CreateOrUpdateDomain creates or replaces a domain.
func (m *Mock) CreateOrUpdateDomain(
	_ context.Context, ref driver.EventGridRef, in driver.EventGridDomainInput,
) (*driver.EventGridDomain, error) {
	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	if !m.domains.Has(refKey(ref)) {
		m.domains.Set(refKey(ref), newDomain(ref, in.InputSchema))
	}

	return m.editDomain(ref, func(d *domainData) {
		d.Domain.Location = cmp.Or(in.Location, defaultLocation)
		d.Domain.Tags = maps.Clone(in.Tags)
		d.Domain.PublicNetworkAccess = cmp.Or(in.PublicNetworkAccess, d.Domain.PublicNetworkAccess)
	})
}

func newDomain(ref driver.EventGridRef, inputSchema string) *domainData {
	return &domainData{
		Domain: driver.EventGridDomain{
			Subscription: ref.Subscription, ResourceGroup: ref.ResourceGroup, Name: ref.Name,
			InputSchema:         cmp.Or(inputSchema, defaultInputSchema),
			PublicNetworkAccess: defaultPublicNetworkAccess,
		},
		Key1:   domainKey(ref.Name, driver.EventGridKey1, 0),
		Key2:   domainKey(ref.Name, driver.EventGridKey2, 0),
		Topics: map[string]struct{}{},
	}
}

// UpdateDomain changes only the fields the input sets.
func (m *Mock) UpdateDomain(
	_ context.Context, ref driver.EventGridRef, in driver.EventGridDomainInput,
) (*driver.EventGridDomain, error) {
	return m.editDomain(ref, func(d *domainData) {
		if in.Tags != nil {
			d.Domain.Tags = maps.Clone(in.Tags)
		}

		d.Domain.PublicNetworkAccess = cmp.Or(in.PublicNetworkAccess, d.Domain.PublicNetworkAccess)
	})
}

// editDomain changes a stored domain and returns a copy of the result.
func (m *Mock) editDomain(ref driver.EventGridRef, fn func(d *domainData)) (*driver.EventGridDomain, error) {
	var out driver.EventGridDomain

	found, _ := m.domains.Mutate(refKey(ref), func(d **domainData) error {
		fn(*d)
		out = (*d).Domain.Clone()

		return nil
	})
	if !found {
		return nil, errDomainNotFound()
	}

	return &out, nil
}

// GetDomain returns one domain.
func (m *Mock) GetDomain(_ context.Context, ref driver.EventGridRef) (*driver.EventGridDomain, error) {
	d, ok := m.domains.Get(refKey(ref))
	if !ok {
		return nil, errDomainNotFound()
	}

	out := d.Domain.Clone()

	return &out, nil
}

// DeleteDomain deletes a domain with its topics.
func (m *Mock) DeleteDomain(ctx context.Context, ref driver.EventGridRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.EventGrid/domains", ref.Name)

	m.resourceMu.Lock()
	defer m.resourceMu.Unlock()

	return m.domains.Delete(refKey(ref)), nil
}

// ListDomains returns a resource group's domains, or a subscription's when
// resourceGroup is empty, ordered by name.
func (m *Mock) ListDomains(_ context.Context, subscription, resourceGroup string) ([]driver.EventGridDomain, error) {
	return listInScope(m.domains.All(), subscription, resourceGroup, (*domainData).ref,
		func(d *domainData) driver.EventGridDomain { return d.Domain.Clone() }), nil
}

func (d *domainData) ref() driver.EventGridRef {
	return driver.EventGridRef{Subscription: d.Domain.Subscription, ResourceGroup: d.Domain.ResourceGroup, Name: d.Domain.Name}
}

// DomainKeys returns the shared access keys of a domain.
func (m *Mock) DomainKeys(_ context.Context, ref driver.EventGridRef) (*driver.EventGridKeys, error) {
	d, ok := m.domains.Get(refKey(ref))
	if !ok {
		return nil, errDomainNotFound()
	}

	return &driver.EventGridKeys{Key1: d.Key1, Key2: d.Key2}, nil
}

// RegenerateDomainKey rotates key1 or key2 and returns both keys.
func (m *Mock) RegenerateDomainKey(_ context.Context, ref driver.EventGridRef, keyName string) (*driver.EventGridKeys, error) {
	var out driver.EventGridKeys

	found, err := m.domains.Mutate(refKey(ref), func(d **domainData) error {
		name := (*d).Domain.Name

		switch keyName {
		case driver.EventGridKey1:
			(*d).Key1 = domainKey(name, keyName, nextKeyGen((*d).Key1))
		case driver.EventGridKey2:
			(*d).Key2 = domainKey(name, keyName, nextKeyGen((*d).Key2))
		default:
			return errKeyName()
		}

		out = driver.EventGridKeys{Key1: (*d).Key1, Key2: (*d).Key2}

		return nil
	})
	if !found {
		return nil, errDomainNotFound()
	}

	if err != nil {
		return nil, err
	}

	return &out, nil
}

// PutDomainTopic makes sure the domain has a topic of that name.
func (m *Mock) PutDomainTopic(_ context.Context, domain driver.EventGridRef, topic string) error {
	found, _ := m.domains.Mutate(refKey(domain), func(d **domainData) error {
		(*d).Topics[topic] = struct{}{}

		return nil
	})
	if !found {
		return errParentDomain(domain.Name)
	}

	return nil
}

// GetDomainTopic returns NotFound when the domain or its topic is absent.
func (m *Mock) GetDomainTopic(_ context.Context, domain driver.EventGridRef, topic string) error {
	d, ok := m.domains.Get(refKey(domain))
	if !ok {
		return errParentDomain(domain.Name)
	}

	if _, ok := d.Topics[topic]; !ok {
		return errors.New(errors.NotFound, "domain topic not found")
	}

	return nil
}

// DeleteDomainTopic deletes a topic of a domain.
func (m *Mock) DeleteDomainTopic(ctx context.Context, domain driver.EventGridRef, topic string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, domain.Subscription, domain.ResourceGroup, "Microsoft.EventGrid/domains/topics",
		domain.Name, topic)

	existed := false

	_, _ = m.domains.Mutate(refKey(domain), func(d **domainData) error {
		_, existed = (*d).Topics[topic]
		delete((*d).Topics, topic)

		return nil
	})

	return existed, nil
}

// ListDomainTopics returns the names of a domain's topics in order.
func (m *Mock) ListDomainTopics(_ context.Context, domain driver.EventGridRef) ([]string, error) {
	d, ok := m.domains.Get(refKey(domain))
	if !ok {
		return nil, errParentDomain(domain.Name)
	}

	return slices.Sorted(maps.Keys(d.Topics)), nil
}

func (m *Mock) purgeDomains(subscription, resourceGroup string) {
	for key, d := range m.domains.All() {
		sc := scope.Scope{Subscription: d.Domain.Subscription, ResourceGroup: d.Domain.ResourceGroup}
		if sc.InResourceGroup(subscription, resourceGroup) {
			m.domains.Delete(key)
		}
	}
}

func errDomainNotFound() error { return errors.New(errors.NotFound, "domain not found") }

func errParentDomain(name string) error {
	return errors.Newf(errors.NotFound, "domain %s not found", name)
}
