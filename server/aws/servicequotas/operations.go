package servicequotas

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) getServiceQuota(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doGetServiceQuota)
}

func (h *Handler) doGetServiceQuota(ctx context.Context, in *getServiceQuotaInput) (any, error) {
	q, err := h.sq.GetServiceQuota(ctx, in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	return &getServiceQuotaOutput{Quota: toWire(q)}, nil
}

func (h *Handler) getDefaultServiceQuota(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doGetDefaultServiceQuota)
}

func (h *Handler) doGetDefaultServiceQuota(ctx context.Context, in *getServiceQuotaInput) (any, error) {
	q, err := h.sq.GetAWSDefaultServiceQuota(ctx, in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	return &getDefaultOutput{Quota: toWire(q)}, nil
}

func (h *Handler) listServiceQuotas(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doListServiceQuotas)
}

func (h *Handler) doListServiceQuotas(ctx context.Context, in *listServiceQuotasInput) (any, error) {
	quotas, err := h.sq.ListServiceQuotas(ctx, in.ServiceCode)
	if err != nil {
		return nil, err
	}

	return listToWire(quotas), nil
}

func (h *Handler) listDefaultServiceQuotas(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doListDefaultServiceQuotas)
}

func (h *Handler) doListDefaultServiceQuotas(ctx context.Context, in *listServiceQuotasInput) (any, error) {
	quotas, err := h.sq.ListAWSDefaultServiceQuotas(ctx, in.ServiceCode)
	if err != nil {
		return nil, err
	}

	return listToWire(quotas), nil
}

func listToWire(quotas []driver.Quota) *listServiceQuotasOutput {
	out := &listServiceQuotasOutput{Quotas: make([]serviceQuota, 0, len(quotas))}
	for i := range quotas {
		out.Quotas = append(out.Quotas, toWire(&quotas[i]))
	}

	return out
}

func toWire(q *driver.Quota) serviceQuota {
	return serviceQuota{
		ServiceCode: q.ServiceCode,
		ServiceName: q.ServiceName,
		QuotaArn:    q.ARN,
		QuotaCode:   q.QuotaCode,
		QuotaName:   q.QuotaName,
		Value:       q.Value,
		Unit:        q.Unit,
		Adjustable:  q.Adjustable,
		GlobalQuota: q.GlobalQuota,
	}
}
