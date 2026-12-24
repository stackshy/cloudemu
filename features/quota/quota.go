// Package quota provides a registry of cloud service quotas (a.k.a. service
// limits): the per service-code + quota-code default value, an optional applied
// value for the account or for one resource, the history of requested increases,
// the tags on applied quotas and the quota request template.
//
// It is the backing store for CloudEmu's AWS Service Quotas wire handler
// (server/aws/servicequotas) and can be consulted directly by Go callers. The
// registry only models the quota values and increase-request lifecycle;
// enforcing a quota against live resource usage (blocking a create once a limit
// is reached) is a separate, cross-service concern that this package does not
// implement.
package quota

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Levels a quota value or an increase request applies at.
const (
	// LevelAccount is a value that applies to the whole account.
	LevelAccount = "ACCOUNT"
	// LevelResource is a value that applies to one resource.
	LevelResource = "RESOURCE"
	// LevelAll selects both levels when filtering.
	LevelAll = "ALL"
)

// ContextAll is the context ID of the account-level value of a resource-level
// quota: it applies to every resource without a value of its own.
const ContextAll = "*"

// PeriodSecond is the period unit of a per-second rate quota.
const PeriodSecond = "SECOND"

// Period is the time span a rate quota is measured over. The zero value means
// the quota is not a rate.
type Period struct {
	Unit  string
	Value int
}

// Context describes the resource a resource-level quota applies to. The zero
// value means the quota is account-level.
type Context struct {
	ID        string // a resource ARN, or ContextAll
	Scope     string
	ScopeType string // the resource type, such as AWS::OpenSearchService::Domain
}

// Quota describes a single service quota: its identity, its AWS default value,
// and the currently applied value (the default unless an override is set).
type Quota struct {
	ServiceCode  string
	ServiceName  string
	QuotaCode    string
	QuotaName    string
	Unit         string
	DefaultValue float64
	Value        float64 // applied value; equals DefaultValue until overridden
	Adjustable   bool
	GlobalQuota  bool
	Period       Period
	Context      Context
	// AppliedAtLevel is the level Value applies at. The registry sets it on the
	// quotas it returns.
	AppliedAtLevel string
}

// Registry is a thread-safe store of quotas and increase requests.
type Registry struct {
	mu     sync.RWMutex
	quotas map[string]*Quota // keyed by key(serviceCode, quotaCode)
	// builtIn returns a fresh copy of the built-in catalog's quotas.
	builtIn func() map[string]*Quota
	// services names the built-in services by code, including those without a
	// quota in the catalog. It does not change after construction.
	services map[string]string
	// custom marks the quotas a caller added or replaced with Set, as opposed to
	// the built-in catalog. A snapshot stores them whole.
	custom map[string]bool
	// resources holds resource-level values: quota key -> context ID -> value.
	resources map[string]map[string]float64
	tags      map[string]map[string]string // keyed by quota key
	requests  []*changeRecord              // newest first
	template  template
	clock     config.Clock

	reviewDelay time.Duration
	onStatus    func(ctx context.Context, cr ChangeRequest)
}

// New returns an empty registry. Callers seed it with Set, or use NewAWSDefaults
// for the built-in AWS quota set.
func New(clock config.Clock) *Registry {
	if clock == nil {
		clock = config.RealClock{}
	}

	return &Registry{
		quotas:    make(map[string]*Quota),
		builtIn:   func() map[string]*Quota { return make(map[string]*Quota) },
		services:  make(map[string]string),
		custom:    make(map[string]bool),
		resources: make(map[string]map[string]float64),
		tags:      make(map[string]map[string]string),
		template:  template{requests: make(map[string]TemplateRequest)},
		clock:     clock,
	}
}

func key(serviceCode, quotaCode string) string {
	return serviceCode + "/" + quotaCode
}

// Set inserts or replaces a quota. The applied Value is initialized to
// DefaultValue when it is zero (i.e. not explicitly set by the caller).
func (r *Registry) Set(q *Quota) {
	r.mu.Lock()
	defer r.mu.Unlock()

	stored := *q
	if stored.Value == 0 {
		stored.Value = stored.DefaultValue
	}

	k := key(stored.ServiceCode, stored.QuotaCode)
	r.quotas[k] = &stored
	r.custom[k] = true
}

// Get returns the applied quota for a service-code + quota-code.
func (r *Registry) Get(serviceCode, quotaCode string) (Quota, error) {
	r.settle(context.Background())

	r.mu.RLock()
	defer r.mu.RUnlock()

	q, ok := r.quotas[key(serviceCode, quotaCode)]
	if !ok {
		return Quota{}, notFound(serviceCode, quotaCode)
	}

	return accountLevel(q), nil
}

// accountLevel copies q out as its account-level value.
func accountLevel(q *Quota) Quota {
	out := *q
	out.AppliedAtLevel = LevelAccount

	return out
}

// Default returns the AWS default quota (ignoring any applied override).
func (r *Registry) Default(serviceCode, quotaCode string) (Quota, error) {
	q, err := r.Get(serviceCode, quotaCode)
	if err != nil {
		return Quota{}, err
	}

	return asDefault(q), nil
}

// asDefault reports q's default value. A default is not applied at any level,
// so neither the level nor the context ID is set.
//
//nolint:gocritic // q is a private copy that is modified and returned.
func asDefault(q Quota) Quota {
	q.Value = q.DefaultValue
	q.AppliedAtLevel = ""
	q.Context.ID = ""

	return q
}

// List returns every applied quota for serviceCode, sorted by quota code. An
// empty serviceCode lists all quotas across every service.
func (r *Registry) List(serviceCode string) []Quota {
	r.settle(context.Background())

	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Quota, 0, len(r.quotas))

	for _, q := range r.quotas {
		if serviceCode == "" || q.ServiceCode == serviceCode {
			out = append(out, accountLevel(q))
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ServiceCode != out[j].ServiceCode {
			return out[i].ServiceCode < out[j].ServiceCode
		}

		return out[i].QuotaCode < out[j].QuotaCode
	})

	return out
}

// ListDefaults returns every quota for serviceCode with its Value set to the AWS
// default, ignoring any applied override. An empty serviceCode lists all quotas
// across every service. Results are sorted like List.
func (r *Registry) ListDefaults(serviceCode string) []Quota {
	out := r.List(serviceCode)
	for i := range out {
		out[i] = asDefault(out[i])
	}

	return out
}

// SetOverride sets the applied value of an existing quota, modeling an approved
// quota change. It fails if the quota is unknown or not adjustable.
func (r *Registry) SetOverride(serviceCode, quotaCode string, value float64) (Quota, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	q, ok := r.quotas[key(serviceCode, quotaCode)]
	if !ok {
		return Quota{}, notFound(serviceCode, quotaCode)
	}

	if !q.Adjustable {
		return Quota{}, cerrors.Newf(cerrors.InvalidArgument,
			"quota %s/%s is not adjustable", serviceCode, quotaCode)
	}

	q.Value = value

	return accountLevel(q), nil
}

func notFound(serviceCode, quotaCode string) error {
	return cerrors.Newf(cerrors.NotFound, "no quota %s for service %s", quotaCode, serviceCode)
}
