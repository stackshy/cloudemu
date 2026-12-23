package quota

import (
	"context"
	"maps"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Service is a service the registry knows.
type Service struct {
	Code string
	Name string
}

// Services returns the built-in services and every other service with at least
// one quota, sorted by code. A built-in service can be without quotas.
func (r *Registry) Services() []Service {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := maps.Clone(r.services)

	for _, q := range r.quotas {
		if _, ok := r.services[q.ServiceCode]; ok {
			continue
		}

		// Quotas of one service normally agree on its name. If they do not, the
		// smallest non-empty one wins, so the result does not depend on map order.
		if cur, ok := names[q.ServiceCode]; !ok || cur == "" || (q.ServiceName != "" && q.ServiceName < cur) {
			names[q.ServiceCode] = q.ServiceName
		}
	}

	out := make([]Service, 0, len(names))
	for code, name := range names {
		out = append(out, Service{Code: code, Name: name})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })

	return out
}

// HasService reports whether Services includes serviceCode.
func (r *Registry) HasService(serviceCode string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, ok := r.services[serviceCode]; ok {
		return true
	}

	for _, q := range r.quotas {
		if q.ServiceCode == serviceCode {
			return true
		}
	}

	return false
}

// GetApplied returns the quota value applied to contextID, a resource ARN. A
// resource without a value of its own gets the account-level one. An empty
// contextID or ContextAll is Get. Only a resource-level quota takes an ARN.
func (r *Registry) GetApplied(serviceCode, quotaCode, contextID string) (Quota, error) {
	r.settle(context.Background())

	r.mu.RLock()
	defer r.mu.RUnlock()

	k := key(serviceCode, quotaCode)

	q, ok := r.quotas[k]
	if !ok {
		return Quota{}, notFound(serviceCode, quotaCode)
	}

	if _, own := r.resources[k][contextID]; !own && contextID != "" && q.Context.Scope == LevelResource {
		return accountLevel(q), nil
	}

	return r.appliedLocked(q, contextID)
}

// appliedLocked returns q as it applies to contextID, at resource level when
// contextID names a resource. A resource without a value of its own starts from
// the account-level value.
func (r *Registry) appliedLocked(q *Quota, contextID string) (Quota, error) {
	if contextID == "" || contextID == ContextAll {
		return accountLevel(q), nil
	}

	if q.Context.Scope != LevelResource {
		return Quota{}, cerrors.Newf(cerrors.InvalidArgument,
			"quota %s/%s is not a resource-level quota and does not take a context ID", q.ServiceCode, q.QuotaCode)
	}

	out := *q
	out.AppliedAtLevel = LevelResource
	out.Context.ID = contextID

	if v, ok := r.resources[key(q.ServiceCode, q.QuotaCode)][contextID]; ok {
		out.Value = v
	}

	return out, nil
}

// ListApplied returns the applied quotas of serviceCode at level: LevelAccount
// (also the meaning of ""), LevelResource or LevelAll. A non-empty quotaCode
// narrows the result to that quota. Results are sorted by quota code, with the
// account-level value before the resource-level ones.
func (r *Registry) ListApplied(serviceCode, quotaCode, level string) []Quota {
	account := r.List(serviceCode)

	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Quota, 0, len(account))

	for i := range account {
		q := &account[i]
		if quotaCode != "" && q.QuotaCode != quotaCode {
			continue
		}

		if level != LevelResource {
			out = append(out, *q)
		}

		if level == LevelResource || level == LevelAll {
			out = append(out, r.resourceValuesLocked(q)...)
		}
	}

	return out
}

// resourceValuesLocked returns the resource-level values of q sorted by ARN.
func (r *Registry) resourceValuesLocked(q *Quota) []Quota {
	values := r.resources[key(q.ServiceCode, q.QuotaCode)]
	out := make([]Quota, 0, len(values))

	for id, v := range values {
		rq := *q
		rq.Value, rq.AppliedAtLevel, rq.Context.ID = v, LevelResource, id
		out = append(out, rq)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Context.ID < out[j].Context.ID })

	return out
}
