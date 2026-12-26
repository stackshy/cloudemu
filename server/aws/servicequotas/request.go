package servicequotas

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) requestIncrease(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doRequestIncrease)
}

func (h *Handler) doRequestIncrease(ctx context.Context, in *requestIncreaseInput) (any, error) {
	cr, err := h.sq.RequestServiceQuotaIncrease(ctx, in.ServiceCode, in.QuotaCode, in.DesiredValue)
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: toWireRequest(cr)}, nil
}

func (h *Handler) getRequestedChange(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doGetRequestedChange)
}

func (h *Handler) doGetRequestedChange(ctx context.Context, in *getRequestedChangeInput) (any, error) {
	cr, err := h.sq.GetRequestedServiceQuotaChange(ctx, in.RequestID)
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: toWireRequest(cr)}, nil
}

func (h *Handler) listHistory(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, (*Handler).doListHistory)
}

func (h *Handler) doListHistory(ctx context.Context, in *listHistoryInput) (any, error) {
	reqs, err := h.sq.ListRequestedServiceQuotaChangeHistory(ctx, in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	out := &listHistoryOutput{RequestedQuotas: make([]requestedQuota, 0, len(reqs))}
	for i := range reqs {
		out.RequestedQuotas = append(out.RequestedQuotas, toWireRequest(&reqs[i]))
	}

	return out, nil
}

func toWireRequest(cr *driver.ChangeRequest) requestedQuota {
	return requestedQuota{
		ID:           cr.ID,
		ServiceCode:  cr.ServiceCode,
		ServiceName:  cr.ServiceName,
		QuotaArn:     cr.QuotaARN,
		QuotaCode:    cr.QuotaCode,
		QuotaName:    cr.QuotaName,
		DesiredValue: cr.DesiredValue,
		Status:       string(cr.Status),
		Unit:         cr.Unit,
		GlobalQuota:  cr.GlobalQuota,
		Created:      float64(cr.Created.Unix()),
		LastUpdated:  float64(cr.LastUpdated.Unix()),
	}
}
