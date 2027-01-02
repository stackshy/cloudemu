// Package insights is the in-memory backend of the Azure Monitor ARM resources:
// metric alerts, action groups, activity log alerts, autoscale settings,
// scheduled query rules, data collection rules and web tests
// (Microsoft.Insights), Log Analytics solutions (Microsoft.OperationsManagement),
// diagnostic settings and action group test notifications. It validates each
// resource the way Azure Monitor does, fills in the fields Azure computes and
// keeps the alarm engine of the monitoring service in step with the metric
// alerts and action groups.
package insights

import (
	"cmp"
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

var _ driver.Insights = (*Mock)(nil)

// Mock is the persisted store. mu serializes the writes that check existing
// state before storing (create-vs-update, per-resource limits, sink conflicts).
type Mock struct {
	containers.Reporter

	mu            sync.Mutex
	resources     *memstore.Store[driver.Resource]
	diagnostics   *memstore.Store[driver.DiagnosticSetting]
	notifications *memstore.Store[driver.TestNotification]
	opts          *config.Options
	alarms        alarmEngine

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty store.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:        writes,
		resources:     memstore.New[driver.Resource](counted),
		diagnostics:   memstore.New[driver.DiagnosticSetting](counted),
		notifications: memstore.New[driver.TestNotification](counted),
		opts:          opts,
	}
}

// SetMonitoring sets the monitoring service that evaluates the metric alerts
// and delivers to the action groups. Without one they are stored only.
func (m *Mock) SetMonitoring(alarms alarmEngine) {
	m.alarms = alarms
}

func resourceKey(sub, rg, typ, name string) string {
	return strings.ToLower(sub + "/" + rg + "/" + typ + "/" + name)
}

func refKey(ref driver.ResourceRef) string {
	return resourceKey(ref.Subscription, ref.ResourceGroup, ref.Type, ref.Name)
}

func notFound(ref driver.ResourceRef) error {
	return cerrors.Newf(cerrors.NotFound, "The Resource '%s/%s' under resource group '%s' was not found.",
		ref.Type, ref.Name, ref.ResourceGroup)
}

// GetResource returns one resource.
func (m *Mock) GetResource(_ context.Context, ref driver.ResourceRef) (*driver.Resource, error) {
	res, ok := m.resources.Get(refKey(ref))
	if !ok {
		return nil, notFound(ref)
	}

	out := res.Clone()

	return &out, nil
}

// CreateOrUpdateResource validates res, fills in its computed fields and stores
// it. It reports whether the resource is new.
func (m *Mock) CreateOrUpdateResource(
	ctx context.Context, res *driver.Resource, apiVersion string,
) (stored *driver.Resource, created bool, err error) {
	next := res.Clone()
	key := resourceKey(res.Subscription, res.ResourceGroup, res.Type, res.Name)

	return m.save(ctx, key, apiVersion, func(*driver.Resource) (*driver.Resource, error) { return &next, nil })
}

// UpdateResource merges update over the stored resource and stores the result.
func (m *Mock) UpdateResource(
	ctx context.Context, ref driver.ResourceRef, update *driver.ResourceUpdate, apiVersion string,
) (*driver.Resource, error) {
	stored, _, err := m.save(ctx, refKey(ref), apiVersion, func(existing *driver.Resource) (*driver.Resource, error) {
		if existing == nil {
			return nil, notFound(ref)
		}

		return merge(existing, update), nil
	})

	return stored, err
}

// merge applies update over a copy of existing.
func merge(existing *driver.Resource, update *driver.ResourceUpdate) *driver.Resource {
	merged := existing.Clone()
	merged.Properties = mergeObject(merged.Properties, update.Properties)
	merged.Extra = mergeObject(merged.Extra, update.Extra)

	if update.Location != "" {
		merged.Location = update.Location
	}

	if update.SetTags {
		merged.Tags = nil

		for k, v := range update.Tags {
			if merged.Tags == nil {
				merged.Tags = make(map[string]string, len(update.Tags))
			}

			merged.Tags[k] = v
		}
	}

	return &merged
}

// mergeObject sets a copy of each key of overlay in base.
func mergeObject(base, overlay map[string]any) map[string]any {
	if base == nil && overlay != nil {
		base = make(map[string]any, len(overlay))
	}

	for k, v := range overlay {
		base[k] = memstore.CloneTree(v)
	}

	return base
}

// save stores what next makes of the resource at key (nil when there is none)
// and hands it to the alarm engine. The previous version comes back when the
// alarm engine refuses it.
func (m *Mock) save(
	ctx context.Context, key, apiVersion string, next func(existing *driver.Resource) (*driver.Resource, error),
) (stored *driver.Resource, created bool, err error) {
	res, existing, err := m.put(key, apiVersion, next)
	if err != nil {
		return nil, false, err
	}

	if err := m.wire(ctx, res); err != nil {
		m.putBack(key, existing)

		return nil, false, err
	}

	out := res.Clone()

	return &out, existing == nil, nil
}

// fillDefaults gives res the location and the empty properties it has when the
// request names none. Scheduled query rules require an explicit region.
func fillDefaults(res *driver.Resource) {
	if !strings.EqualFold(res.Type, driver.TypeScheduledQueryRules) {
		res.Location = cmp.Or(res.Location, "global")
	}

	if res.Properties == nil {
		res.Properties = map[string]any{}
	}
}

// checkLocation requires a location on a scheduled query rule and refuses
// moving an existing rule to a different region.
func checkLocation(res, existing *driver.Resource) error {
	if !strings.EqualFold(res.Type, driver.TypeScheduledQueryRules) {
		return nil
	}

	if strings.TrimSpace(res.Location) == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, "LocationRequired",
			"The location property is required for this definition.")
	}

	if existing != nil && existing.Location != "" &&
		subsdriver.NormalizeLocation(existing.Location) != subsdriver.NormalizeLocation(res.Location) {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, "InvalidResourceLocation",
			"The resource '%s' already exists in location '%s'. A resource with the same name cannot be created in location '%s'.",
			res.Name, existing.Location, res.Location)
	}

	return nil
}

func (m *Mock) put(
	key, apiVersion string, next func(existing *driver.Resource) (*driver.Resource, error),
) (res, existing *driver.Resource, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if old, ok := m.resources.Get(key); ok {
		existing = &old
	}

	if res, err = next(existing); err != nil {
		return nil, nil, err
	}

	if res.Type == driver.TypeMetricAlerts {
		if err := m.checkActionGroups(actionGroupIDs(res.Properties)); err != nil {
			return nil, nil, err
		}
	}

	fillDefaults(res)

	if err := checkLocation(res, existing); err != nil {
		return nil, nil, err
	}

	if err := validate(res); err != nil {
		return nil, nil, err
	}

	applyComputed(res, existing, apiVersion)
	m.resources.Set(key, *res)

	return res, existing, nil
}

// putBack undoes a write: the previous version returns, or the new resource goes.
func (m *Mock) putBack(key string, previous *driver.Resource) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if previous == nil {
		m.resources.Delete(key)

		return
	}

	m.resources.Set(key, *previous)
}

// DeleteResource removes a resource, reporting whether it existed. An action
// group that an alert names is refused: a breach could no longer resolve it.
func (m *Mock) DeleteResource(ctx context.Context, ref driver.ResourceRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, ProviderOf(ref.Type)+"/"+ref.Type, ref.Name)

	res, ok, err := m.remove(ref)
	if err != nil || !ok {
		return false, err
	}

	m.unwire(ctx, &res)

	return true, nil
}

func (m *Mock) remove(ref driver.ResourceRef) (res driver.Resource, ok bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.EqualFold(ref.Type, driver.TypeActionGroups) {
		if user := m.actionGroupUser(actionGroupID(ref)); user != "" {
			return res, false, cerrors.Newf(cerrors.FailedPrecondition,
				"action group %q is in use by %s and cannot be deleted", ref.Name, user)
		}
	}

	res, ok = m.resources.Get(refKey(ref))
	m.resources.Delete(refKey(ref))

	return res, ok, nil
}

// ListResources returns the resources of one type in a subscription, narrowed
// to one resource group when rg is not empty, sorted by group and name.
func (m *Mock) ListResources(_ context.Context, sub, rg, typ string) ([]driver.Resource, error) {
	found := m.filter(func(r *driver.Resource) bool {
		return strings.EqualFold(r.Subscription, sub) && strings.EqualFold(r.Type, typ) &&
			(rg == "" || strings.EqualFold(r.ResourceGroup, rg))
	})

	out := make([]driver.Resource, 0, len(found))
	for i := range found {
		out = append(out, found[i].Clone())
	}

	return out, nil
}

// ofType returns every resource of one type across all scopes. The values are
// the stored ones: read only.
func (m *Mock) ofType(typ string) []driver.Resource {
	return m.filter(func(r *driver.Resource) bool { return strings.EqualFold(r.Type, typ) })
}

func (m *Mock) filter(keep func(*driver.Resource) bool) []driver.Resource {
	var out []driver.Resource

	for _, r := range m.resources.All() {
		if keep(&r) {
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

// Purge deletes every resource and diagnostic setting in sub/rg.
// The in-use check of an action group does not apply: the alerts of the group
// go with it.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	removed := m.filter(func(r *driver.Resource) bool {
		return strings.EqualFold(r.Subscription, in.Subscription) && strings.EqualFold(r.ResourceGroup, in.ResourceGroup)
	})

	for i := range removed {
		r := &removed[i]
		m.resources.Delete(resourceKey(r.Subscription, r.ResourceGroup, r.Type, r.Name))
	}

	for i := range removed {
		m.unwire(ctx, &removed[i])
	}

	m.purgeDiagnostics(in.Subscription, in.ResourceGroup)

	return nil
}

func badRequest(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidDefinition, format, args...)
}

func invalidPayload(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidDataFlow, format, args...)
}
