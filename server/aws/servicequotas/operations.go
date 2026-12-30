package servicequotas

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) listServices(ctx context.Context, in *listServicesInput) (any, error) {
	lister, err := capability[driver.ServiceLister](h, "ListServices")
	if err != nil {
		return nil, err
	}

	services, next, err := lister.ListServices(ctx, &driver.ListServicesInput{Page: in.page()})
	if err != nil {
		return nil, err
	}

	return &listServicesOutput{
		Services:  convert(services, func(s *driver.Service) serviceInfo { return serviceInfo{ServiceCode: s.Code, ServiceName: s.Name} }),
		NextToken: next,
	}, nil
}

func (h *Handler) getServiceQuota(ctx context.Context, in *getServiceQuotaInput) (any, error) {
	q, err := h.appliedQuota(ctx, &driver.GetQuotaInput{
		ServiceCode: in.ServiceCode, QuotaCode: in.QuotaCode, ContextID: in.ContextID,
	})
	if err != nil {
		return nil, err
	}

	return &quotaOutput{Quota: toWire(q)}, nil
}

func (h *Handler) getDefaultServiceQuota(ctx context.Context, in *getServiceQuotaInput) (any, error) {
	q, err := h.sq.GetAWSDefaultServiceQuota(ctx, in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	return &quotaOutput{Quota: toWire(q)}, nil
}

func (h *Handler) listServiceQuotas(ctx context.Context, in *listServiceQuotasInput) (any, error) {
	quotas, next, err := h.quotasPage(ctx, &driver.ListQuotasInput{
		ServiceCode: in.ServiceCode, QuotaCode: in.QuotaCode, AppliedAtLevel: in.QuotaAppliedAtLevel, Page: in.page(),
	})
	if err != nil {
		return nil, err
	}

	return &listServiceQuotasOutput{Quotas: convert(quotas, toWire), NextToken: next}, nil
}

func (h *Handler) listDefaultServiceQuotas(ctx context.Context, in *listServiceQuotasInput) (any, error) {
	quotas, next, err := h.defaultQuotasPage(ctx, &driver.ListQuotasInput{ServiceCode: in.ServiceCode, Page: in.page()})
	if err != nil {
		return nil, err
	}

	return &listServiceQuotasOutput{Quotas: convert(quotas, toWire), NextToken: next}, nil
}

func (p *pageInput) page() driver.Page {
	return driver.Page{MaxResults: p.MaxResults, NextToken: p.NextToken}
}

// convert returns items in their wire shape, an empty list for none.
func convert[T, W any](items []T, one func(*T) W) []W {
	out := make([]W, 0, len(items))
	for i := range items {
		out = append(out, one(&items[i]))
	}

	return out
}

func toWire(q *driver.Quota) serviceQuota {
	out := serviceQuota{
		ServiceCode:         q.ServiceCode,
		ServiceName:         q.ServiceName,
		QuotaArn:            q.ARN,
		QuotaCode:           q.QuotaCode,
		QuotaName:           q.QuotaName,
		Value:               q.Value,
		Unit:                q.Unit,
		Adjustable:          q.Adjustable,
		GlobalQuota:         q.GlobalQuota,
		QuotaAppliedAtLevel: q.AppliedAtLevel,
		QuotaContext:        contextToWire(q.Context),
	}

	if q.Period != (driver.Period{}) {
		out.Period = &quotaPeriod{PeriodUnit: q.Period.Unit, PeriodValue: q.Period.Value}
	}

	return out
}

// contextToWire returns nil for an account-level quota, which has no context.
func contextToWire(c driver.Context) *quotaContext {
	if c.Scope == "" {
		return nil
	}

	return &quotaContext{ContextID: c.ID, ContextScope: c.Scope, ContextScopeType: c.ScopeType}
}
