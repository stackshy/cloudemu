// Package servicequotas is an in-memory AWS Service Quotas for one region:
// the default quotas of the AWS services, the values applied over them for the
// account or one resource, the requests to raise them with their approval, the
// tags on applied quotas and the quota request template. It reports quotas and
// does not enforce them on the resources other services create.
package servicequotas

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const arnService = "servicequotas"

var (
	_ driver.ServiceQuotas      = (*Mock)(nil)
	_ driver.ServiceLister      = (*Mock)(nil)
	_ driver.ContextGetter      = (*Mock)(nil)
	_ driver.QuotaPager         = (*Mock)(nil)
	_ driver.IncreaseRequester  = (*Mock)(nil)
	_ driver.SupportCaseCreator = (*Mock)(nil)
	_ driver.HistoryPager       = (*Mock)(nil)
	_ driver.Tagger             = (*Mock)(nil)
	_ driver.RequestTemplate    = (*Mock)(nil)
	_ config.Tickable           = (*Mock)(nil)
)

// Mock is the Service Quotas state of one region.
type Mock struct {
	opts      *config.Options
	trail     Trail
	publisher awsevents.Publisher

	mu        sync.RWMutex
	custom    map[string]driver.Quota       // quotas set over the built-in ones, by quotaKey
	applied   map[string]float64            // account-level values applied to built-in quotas, by quotaKey
	resources map[string]map[string]float64 // resource-level values, by quotaKey and resource ARN
	tags      map[string]map[string]string  // by quotaKey
	requests  []changeRecord                // oldest first; never removed, so the index is a stable position

	templateOn       bool
	templateRequests map[string]driver.TemplateRequest // by templateKey

	reviewDelay *time.Duration // set by SetReviewDelay; nil for the default
}

// New returns a region with the AWS default quotas and no requests.
func New(opts *config.Options) *Mock {
	return &Mock{
		opts:             opts,
		custom:           map[string]driver.Quota{},
		applied:          map[string]float64{},
		resources:        map[string]map[string]float64{},
		tags:             map[string]map[string]string{},
		templateRequests: map[string]driver.TemplateRequest{},
	}
}

func quotaKey(serviceCode, quotaCode string) string { return serviceCode + "/" + quotaCode }

// SetQuota adds a quota or replaces one. A zero Value applies DefaultValue.
func (m *Mock) SetQuota(q *driver.Quota) {
	if q == nil {
		return
	}

	stored := *q
	if stored.Value == 0 {
		stored.Value = stored.DefaultValue
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := quotaKey(stored.ServiceCode, stored.QuotaCode)
	m.custom[k] = stored
	delete(m.applied, k)
}

// SetQuotaValue applies a value to a quota, as AWS does when it approves an
// increase. The quota must be adjustable, and the value one an increase can
// ask for.
func (m *Mock) SetQuotaValue(serviceCode, quotaCode string, value float64) error {
	if err := validate(desiredValue(&value)); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.adjustable(serviceCode, quotaCode); err != nil {
		return err
	}

	m.applyValue(quotaKey(serviceCode, quotaCode), value)

	return nil
}

// applyValue sets the account-level value of a quota that exists. The caller
// holds mu.
func (m *Mock) applyValue(k string, value float64) {
	if q, ok := m.custom[k]; ok {
		q.Value = value
		m.custom[k] = q

		return
	}

	m.applied[k] = value
}

// GetServiceQuota returns a quota with the value applied to the account.
func (m *Mock) GetServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*driver.Quota, error) {
	return m.GetServiceQuotaForContext(ctx, &driver.GetQuotaInput{ServiceCode: serviceCode, QuotaCode: quotaCode})
}

// GetServiceQuotaForContext returns a quota with the value applied to one
// resource. A resource without a value of its own gets the account-level one.
//
//cloudemu:name GetServiceQuota
func (m *Mock) GetServiceQuotaForContext(ctx context.Context, in *driver.GetQuotaInput) (*driver.Quota, error) {
	in = orZero(in)

	if err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode)); err != nil {
		return nil, err
	}

	m.settle(ctx)

	m.mu.RLock()
	defer m.mu.RUnlock()

	q, err := m.quota(in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	contextID := in.ContextID
	if _, own := m.resources[quotaKey(q.ServiceCode, q.QuotaCode)][contextID]; !own && q.Context.Scope == driver.LevelResource {
		contextID = ""
	}

	return m.appliedTo(&q, contextID)
}

// appliedTo returns q as it applies to contextID, at resource level when
// contextID names a resource. A resource without a value of its own starts from
// the account-level value. The caller holds mu.
func (m *Mock) appliedTo(q *driver.Quota, contextID string) (*driver.Quota, error) {
	if contextID == "" || contextID == driver.ContextAll {
		return q, nil
	}

	if q.Context.Scope != driver.LevelResource {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"quota %s/%s is not a resource-level quota and does not take a context ID", q.ServiceCode, q.QuotaCode)
	}

	out := *q
	out.AppliedAtLevel = driver.LevelResource
	out.Context.ID = contextID

	if v, ok := m.resources[quotaKey(q.ServiceCode, q.QuotaCode)][contextID]; ok {
		out.Value = v
	}

	return &out, nil
}

// GetAWSDefaultServiceQuota returns a quota with its AWS default value.
func (m *Mock) GetAWSDefaultServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*driver.Quota, error) {
	q, err := m.GetServiceQuota(ctx, serviceCode, quotaCode)
	if err != nil {
		return nil, err
	}

	asDefault(q)

	return q, nil
}

// asDefault turns q into its default. A default is not applied at any level, so
// neither the level nor the context id is set.
func asDefault(q *driver.Quota) {
	q.Value = q.DefaultValue
	q.AppliedAtLevel = ""
	q.Context.ID = ""
}

// ListServiceQuotas returns a service's quotas with their applied values,
// ordered by service and quota code, or the quotas of every service when
// serviceCode is empty.
func (m *Mock) ListServiceQuotas(ctx context.Context, serviceCode string) ([]driver.Quota, error) {
	return m.listQuotas(ctx, &driver.ListQuotasInput{ServiceCode: serviceCode})
}

// ListAWSDefaultServiceQuotas is ListServiceQuotas with the AWS default
// values.
func (m *Mock) ListAWSDefaultServiceQuotas(ctx context.Context, serviceCode string) ([]driver.Quota, error) {
	out, err := m.ListServiceQuotas(ctx, serviceCode)

	for i := range out {
		asDefault(&out[i])
	}

	return out, err
}

// ListServiceQuotasPage returns one page of a service's applied quotas at the
// level asked for.
//
//cloudemu:name ListServiceQuotas
func (m *Mock) ListServiceQuotasPage(
	ctx context.Context, in *driver.ListQuotasInput,
) (quotas []driver.Quota, next string, err error) {
	in = orZero(in)

	err = validate(serviceCode(in.ServiceCode), optional(quotaCode(in.QuotaCode)),
		level("quotaAppliedAtLevel", in.AppliedAtLevel), pageSize(&in.Page))
	if err != nil {
		return nil, "", err
	}

	all, err := m.listQuotas(ctx, in)
	if err != nil {
		return nil, "", err
	}

	return quotaPage(all, &in.Page)
}

// ListAWSDefaultServiceQuotasPage returns one page of a service's quotas with
// the AWS default values.
//
//cloudemu:name ListAWSDefaultServiceQuotas
func (m *Mock) ListAWSDefaultServiceQuotasPage(
	ctx context.Context, in *driver.ListQuotasInput,
) (quotas []driver.Quota, next string, err error) {
	in = orZero(in)

	err = validate(serviceCode(in.ServiceCode), pageSize(&in.Page))
	if err != nil {
		return nil, "", err
	}

	all, err := m.ListAWSDefaultServiceQuotas(ctx, in.ServiceCode)
	if err != nil {
		return nil, "", err
	}

	return quotaPage(all, &in.Page)
}

// quotaPage cuts a page out of the quotas of one service.
func quotaPage(quotas []driver.Quota, p *driver.Page) (page []driver.Quota, next string, err error) {
	position := func(i int) []string {
		// "ACCOUNT" sorts before "RESOURCE", and a default has no level.
		return []string{quotas[i].QuotaCode, quotas[i].AppliedAtLevel, quotas[i].Context.ID}
	}

	return pageOf(quotas, position, pagination.Ascending, p)
}

// listQuotas returns the applied quotas in selects, of every service when it
// names none.
func (m *Mock) listQuotas(ctx context.Context, in *driver.ListQuotasInput) ([]driver.Quota, error) {
	if err := validate(optional(serviceCode(in.ServiceCode))); err != nil {
		return nil, err
	}

	m.settle(ctx)

	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.knownService(in.ServiceCode); err != nil {
		return nil, err
	}

	var out []driver.Quota

	account := m.accountQuotas(in.ServiceCode, in.QuotaCode)
	for i := range account {
		if in.AppliedAtLevel != driver.LevelResource {
			out = append(out, account[i])
		}

		if in.AppliedAtLevel == driver.LevelResource || in.AppliedAtLevel == driver.LevelAll {
			out = append(out, m.resourceValues(&account[i])...)
		}
	}

	return out, nil
}

// accountQuotas returns the quotas of a service and quota code with their
// account-level values, ordered by code; "" takes every one. The caller holds
// mu.
func (m *Mock) accountQuotas(serviceCode, quotaCode string) []driver.Quota {
	var out []driver.Quota

	add := func(q *driver.Quota) {
		if (serviceCode == "" || q.ServiceCode == serviceCode) && (quotaCode == "" || q.QuotaCode == quotaCode) {
			out = append(out, m.inForce(q))
		}
	}

	defaults := defaultQuotas()
	for i := range defaults {
		if _, replaced := m.custom[quotaKey(defaults[i].ServiceCode, defaults[i].QuotaCode)]; !replaced {
			add(&defaults[i])
		}
	}

	for _, q := range m.custom {
		add(&q)
	}

	slices.SortFunc(out, func(a, b driver.Quota) int {
		if c := strings.Compare(a.ServiceCode, b.ServiceCode); c != 0 {
			return c
		}

		return strings.Compare(a.QuotaCode, b.QuotaCode)
	})

	return out
}

// resourceValues returns the resource-level values of q ordered by ARN. The
// caller holds mu.
func (m *Mock) resourceValues(q *driver.Quota) []driver.Quota {
	values := m.resources[quotaKey(q.ServiceCode, q.QuotaCode)]
	out := make([]driver.Quota, 0, len(values))

	for id, v := range values {
		rq := *q
		rq.Value, rq.AppliedAtLevel, rq.Context.ID = v, driver.LevelResource, id
		out = append(out, rq)
	}

	slices.SortFunc(out, func(a, b driver.Quota) int { return strings.Compare(a.Context.ID, b.Context.ID) })

	return out
}

// quota returns the quota in force at account level. The caller holds mu.
func (m *Mock) quota(serviceCode, quotaCode string) (driver.Quota, error) {
	k := quotaKey(serviceCode, quotaCode)

	q, ok := m.custom[k]
	if !ok {
		q, ok = defaultQuota(k)
	}

	if !ok {
		return driver.Quota{}, cerrors.Newf(cerrors.NotFound, "no quota %s for service %s", quotaCode, serviceCode)
	}

	return m.inForce(&q), nil
}

// inForce returns a set or built-in quota with its account-level value and its
// ARN. The caller holds mu.
func (m *Mock) inForce(q *driver.Quota) driver.Quota {
	out := *q
	k := quotaKey(q.ServiceCode, q.QuotaCode)

	if v, ok := m.applied[k]; ok {
		out.Value = v
	}

	out.ARN = idgen.AWSARN(arnService, m.opts.Region, m.opts.AccountID, k)
	out.AppliedAtLevel = driver.LevelAccount

	return out
}

// adjustable is quota for a quota that can be raised. The caller holds mu.
func (m *Mock) adjustable(serviceCode, quotaCode string) (driver.Quota, error) {
	q, err := m.quota(serviceCode, quotaCode)
	if err == nil && !q.Adjustable {
		err = cerrors.Newf(cerrors.InvalidArgument, "quota %s/%s is not adjustable", serviceCode, quotaCode)
	}

	return q, err
}
