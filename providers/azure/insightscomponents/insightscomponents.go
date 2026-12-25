// Package insightscomponents holds Azure Application Insights components
// (Microsoft.Insights/components) in a persisted store, so serve --persist keeps
// them, their computed keys and their billing features across a restart. The ARM
// wire handler in server/azure/appinsights owns the request semantics.
package insightscomponents

import (
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// creationDateFormat is the offset form Azure emits for CreationDate and an API
// key's createdDate (e.g. 2017-01-24T01:05:38.5934061+00:00).
const creationDateFormat = "2006-01-02T15:04:05.9999999-07:00"

// Component is a stored Application Insights component. The writable properties
// are kept in Props as a generic map so a GET/LIST echoes back exactly what the
// caller PUT (plus the injected defaults), while the fields Azure computes ONCE
// at create (InstrumentationKey, AppID, TenantID, CreationDate) are held as
// dedicated fields so they never change on a subsequent PUT/PATCH. Real Azure
// documents that "you cannot specify a different value for InstrumentationKey
// nor AppId in the Put operation", so regenerating them per-GET would be
// perpetual Terraform drift.
type Component struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Kind          string
	Tags          map[string]string

	// Computed once at create and never mutated afterwards.
	InstrumentationKey string
	AppID              string
	TenantID           string
	CreationDate       string

	// Writable properties (Application_Type, Flow_Type, RetentionInDays, ...) as
	// supplied by the caller with defaults filled in.
	Props map[string]any

	// Billing is the currentbillingfeatures child as last PUT, nil until the
	// first write (a read then returns the defaults). It lives and dies with the
	// component.
	Billing map[string]any

	// APIKeys are the component's API keys, in creation order.
	APIKeys []APIKey
}

// Mock is the component store, keyed case-insensitively by the component's full
// (subscription, resourceGroup, name) scope. Component names are unique only
// within a subscription and resource group, so all three segments key the entry.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	store *memstore.Store[*Component]
	clock config.Clock
}

// New returns an empty component store whose create times come from clock.
func New(clock config.Clock) *Mock {
	return &Mock{store: memstore.New[*Component](), clock: clock}
}

func (m *Mock) now() string { return m.clock.Now().UTC().Format(creationDateFormat) }

func key(sub, rg, name string) string {
	return strings.ToLower(sub + "/" + rg + "/" + name)
}

// Get returns the component at sub/rg/name. Callers copy before mutating.
func (m *Mock) Get(sub, rg, name string) (*Component, bool) {
	return m.store.Get(key(sub, rg, name))
}

// Set stores c under its (subscription, resourceGroup, name) scope. A
// component without a CreationDate is a new one: Set stamps it in c.
func (m *Mock) Set(c *Component) {
	if c.CreationDate == "" {
		c.CreationDate = m.now()
	}

	m.store.Set(key(c.Subscription, c.ResourceGroup, c.Name), c)
}

// Delete removes the component at sub/rg/name, reporting whether it existed.
func (m *Mock) Delete(sub, rg, name string) bool {
	return m.store.Delete(key(sub, rg, name))
}

// ListBy returns every component in a subscription, optionally narrowed to one
// resource group (an empty resourceGroup lists the whole subscription), sorted
// by store key so the list order is deterministic.
func (m *Mock) ListBy(sub, resourceGroup string) []*Component {
	all := m.store.All()

	keys := make([]string, 0, len(all))

	for k, c := range all {
		if !strings.EqualFold(c.Subscription, sub) {
			continue
		}

		if resourceGroup != "" && !strings.EqualFold(c.ResourceGroup, resourceGroup) {
			continue
		}

		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := make([]*Component, 0, len(keys))
	for _, k := range keys {
		out = append(out, all[k])
	}

	return out
}

// Purge deletes every component under sub/rg, backing the resource-group cascade.
func (m *Mock) Purge(sub, rg string) {
	for k, c := range m.store.All() {
		if strings.EqualFold(c.Subscription, sub) && strings.EqualFold(c.ResourceGroup, rg) {
			m.store.Delete(k)
		}
	}
}
