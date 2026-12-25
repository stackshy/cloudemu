// Package insights holds the Azure Monitor ARM resources that have no portable
// driver behind them: metric alerts, action groups, activity log alerts,
// autoscale settings, scheduled query rules, data collection rules and web tests
// (Microsoft.Insights), Log Analytics solutions (Microsoft.OperationsManagement),
// diagnostic settings and action group test notifications. The store validates
// each resource the way Azure Monitor does and fills in the fields Azure
// computes, and it is Snapshottable so serve --persist keeps it. The wire
// handlers in server/azure/monitor only translate ARM requests onto it.
package insights

import (
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// ARM resource provider namespaces served by this store.
const (
	ProviderInsights   = "Microsoft.Insights"
	ProviderOperations = "Microsoft.OperationsManagement"
)

// Resource types, spelled as the REST reference spells them.
const (
	TypeMetricAlerts        = "metricAlerts"
	TypeActionGroups        = "actionGroups"
	TypeActivityLogAlerts   = "activityLogAlerts"
	TypeAutoscaleSettings   = "autoscaleSettings"
	TypeScheduledQueryRules = "scheduledQueryRules"
	TypeDataCollectionRules = "dataCollectionRules"
	TypeWebTests            = "webtests"
	TypeSolutions           = "solutions"
)

// Resource is one stored ARM resource. Properties holds the caller's properties
// plus the computed ones. Extra holds the other top-level fields a type uses
// (kind, plan, identity, etag) so they round-trip.
type Resource struct {
	Subscription  string            `json:"subscription"`
	ResourceGroup string            `json:"resourceGroup"`
	Type          string            `json:"type"`
	Name          string            `json:"name"`
	Location      string            `json:"location,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Properties    map[string]any    `json:"properties,omitempty"`
	Extra         map[string]any    `json:"extra,omitempty"`
}

// Mock is the persisted store. mu serializes the writes that check existing
// state before storing (create-vs-update, per-resource limits, sink conflicts).
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu            sync.Mutex
	resources     *memstore.Store[*Resource]
	diagnostics   *memstore.Store[*DiagnosticSetting]
	notifications *memstore.Store[*TestNotification]
	opts          *config.Options
}

// New returns an empty store. A nil opts uses the real clock.
func New(opts *config.Options) *Mock {
	if opts == nil {
		opts = config.NewOptions()
	}

	return &Mock{
		resources:     memstore.New[*Resource](),
		diagnostics:   memstore.New[*DiagnosticSetting](),
		notifications: memstore.New[*TestNotification](),
		opts:          opts,
	}
}

func resourceKey(sub, rg, typ, name string) string {
	return strings.ToLower(sub + "/" + rg + "/" + typ + "/" + name)
}

// Get returns the resource of type typ named name in sub/rg.
func (m *Mock) Get(sub, rg, typ, name string) (*Resource, bool) {
	return m.resources.Get(resourceKey(sub, rg, typ, name))
}

// Put validates res, fills in its computed fields and stores it. apiVersion is
// the request's api-version, recorded by types that report the version they
// were created with. It reports whether the resource is new.
func (m *Mock) Put(res *Resource, apiVersion string) (stored *Resource, created bool, err error) {
	if res.Properties == nil {
		res.Properties = map[string]any{}
	}

	if err := validate(res); err != nil {
		return nil, false, err
	}

	key := resourceKey(res.Subscription, res.ResourceGroup, res.Type, res.Name)

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, existed := m.resources.Get(key)

	applyComputed(res, existing, apiVersion)
	m.resources.Set(key, res)

	return res, !existed, nil
}

// PutBack stores res as it is, with no validation and no computed fields. The
// handler puts the previous version back with it when the wiring of a write
// fails.
func (m *Mock) PutBack(res *Resource) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.resources.Set(resourceKey(res.Subscription, res.ResourceGroup, res.Type, res.Name), res)
}

// Delete removes a resource, reporting whether it existed.
func (m *Mock) Delete(sub, rg, typ, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.resources.Delete(resourceKey(sub, rg, typ, name))
}

// List returns the resources of one type in a subscription, narrowed to one
// resource group when rg is not empty, sorted by name.
func (m *Mock) List(sub, rg, typ string) []*Resource {
	out := m.filter(func(r *Resource) bool {
		return strings.EqualFold(r.Subscription, sub) && strings.EqualFold(r.Type, typ) &&
			(rg == "" || strings.EqualFold(r.ResourceGroup, rg))
	})

	return out
}

// ListType returns every resource of one type across all scopes, for
// cross-resource reference checks.
func (m *Mock) ListType(typ string) []*Resource {
	return m.filter(func(r *Resource) bool { return strings.EqualFold(r.Type, typ) })
}

func (m *Mock) filter(keep func(*Resource) bool) []*Resource {
	var out []*Resource

	for _, r := range m.resources.All() {
		if keep(r) {
			out = append(out, r)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].ResourceGroup, out[j].ResourceGroup) {
			return strings.ToLower(out[i].ResourceGroup) < strings.ToLower(out[j].ResourceGroup)
		}

		return out[i].Name < out[j].Name
	})

	return out
}

// PurgeResourceGroup deletes every resource and diagnostic setting in sub/rg
// and returns the removed resources.
func (m *Mock) PurgeResourceGroup(sub, rg string) []*Resource {
	var removed []*Resource

	for k, r := range m.resources.All() {
		if strings.EqualFold(r.Subscription, sub) && strings.EqualFold(r.ResourceGroup, rg) {
			removed = append(removed, r)

			m.resources.Delete(k)
		}
	}

	m.purgeDiagnostics(sub, rg)

	return removed
}
