package servicequotas

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

func (h *Handler) listServices(in *listServicesInput) (any, error) {
	if err := validate(in.constraint()); err != nil {
		return nil, err
	}

	services, next, err := page(h.reg.Services(), &in.pageInput, func(s *quota.Service) serviceInfo {
		return serviceInfo{ServiceCode: s.Code, ServiceName: s.Name}
	})
	if err != nil {
		return nil, err
	}

	return &listServicesOutput{Services: services, NextToken: next}, nil
}

func (h *Handler) getServiceQuota(in *getServiceQuotaInput) (any, error) {
	if err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode)); err != nil {
		return nil, err
	}

	q, err := h.reg.GetApplied(in.ServiceCode, in.QuotaCode, in.ContextID)
	if err != nil {
		return nil, err
	}

	return &quotaOutput{Quota: h.toWire(&q)}, nil
}

func (h *Handler) getDefaultServiceQuota(in *getServiceQuotaInput) (any, error) {
	if err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode)); err != nil {
		return nil, err
	}

	q, err := h.reg.Default(in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	return &quotaOutput{Quota: h.toWire(&q)}, nil
}

func (h *Handler) listServiceQuotas(in *listServiceQuotasInput) (any, error) {
	err := validate(serviceCode(in.ServiceCode), optional(quotaCode(in.QuotaCode)),
		level("quotaAppliedAtLevel", in.QuotaAppliedAtLevel), in.constraint())
	if err != nil {
		return nil, err
	}

	if err := h.knownService(in.ServiceCode); err != nil {
		return nil, err
	}

	return h.quotaPage(h.reg.ListApplied(in.ServiceCode, in.QuotaCode, in.QuotaAppliedAtLevel), &in.pageInput)
}

func (h *Handler) listDefaultServiceQuotas(in *listServiceQuotasInput) (any, error) {
	if err := validate(serviceCode(in.ServiceCode), in.constraint()); err != nil {
		return nil, err
	}

	if err := h.knownService(in.ServiceCode); err != nil {
		return nil, err
	}

	return h.quotaPage(h.reg.ListDefaults(in.ServiceCode), &in.pageInput)
}

func (h *Handler) quotaPage(quotas []quota.Quota, in *pageInput) (any, error) {
	out, next, err := page(quotas, in, h.toWire)
	if err != nil {
		return nil, err
	}

	return &listServiceQuotasOutput{Quotas: out, NextToken: next}, nil
}

// knownService rejects a service code ListServices does not return.
func (h *Handler) knownService(code string) error {
	if h.reg.HasService(code) {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "no service with service code %s", code)
}

// quotaArn builds the Service Quotas ARN for a quota, e.g.
// arn:aws:servicequotas:us-east-1:000000000000:ec2/L-1216C47A.
func (h *Handler) quotaArn(serviceCode, quotaCode string) string {
	return idgen.AWSARN(arnService, h.region, h.accountID, serviceCode+"/"+quotaCode)
}

func (h *Handler) toWire(q *quota.Quota) serviceQuota {
	out := serviceQuota{
		ServiceCode:         q.ServiceCode,
		ServiceName:         q.ServiceName,
		QuotaArn:            h.quotaArn(q.ServiceCode, q.QuotaCode),
		QuotaCode:           q.QuotaCode,
		QuotaName:           q.QuotaName,
		Value:               q.Value,
		Unit:                q.Unit,
		Adjustable:          q.Adjustable,
		GlobalQuota:         q.GlobalQuota,
		QuotaAppliedAtLevel: q.AppliedAtLevel,
		QuotaContext:        contextToWire(q.Context),
	}

	if q.Period != (quota.Period{}) {
		out.Period = &quotaPeriod{PeriodUnit: q.Period.Unit, PeriodValue: q.Period.Value}
	}

	return out
}

// contextToWire returns nil for an account-level quota, which has no context.
func contextToWire(c quota.Context) *quotaContext {
	if c.Scope == "" {
		return nil
	}

	return &quotaContext{ContextID: c.ID, ContextScope: c.Scope, ContextScopeType: c.ScopeType}
}
