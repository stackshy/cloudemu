package servicequotas

import (
	"context"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const millisPerSecond = 1000

func (h *Handler) requestIncrease(w http.ResponseWriter, r *http.Request) {
	route(func(ctx context.Context, in *requestIncreaseInput) (any, error) {
		return h.doRequestIncrease(ctx, in, h.callerARN(r))
	})(w, r)
}

// callerARN returns who sent the request, "" without a resolver.
func (h *Handler) callerARN(r *http.Request) string {
	if h.identities == nil {
		return ""
	}

	return h.identities.Resolve(r).ARN
}

func (h *Handler) doRequestIncrease(ctx context.Context, in *requestIncreaseInput, callerARN string) (any, error) {
	cr, err := h.increase(ctx, &driver.IncreaseInput{
		ServiceCode:   in.ServiceCode,
		QuotaCode:     in.QuotaCode,
		DesiredValue:  in.DesiredValue,
		ContextID:     in.ContextID,
		CallerARN:     callerARN,
		NoSupportCase: in.SupportCaseAllowed != nil && !*in.SupportCaseAllowed,
	})
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: toWireRequest(cr)}, nil
}

func (h *Handler) createSupportCase(ctx context.Context, in *requestIDInput) (any, error) {
	cases, err := capability[driver.SupportCaseCreator](h, "CreateSupportCase")
	if err != nil {
		return nil, err
	}

	if _, err := cases.CreateSupportCase(ctx, in.RequestID); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) getRequestedChange(ctx context.Context, in *requestIDInput) (any, error) {
	cr, err := h.sq.GetRequestedServiceQuotaChange(ctx, in.RequestID)
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: toWireRequest(cr)}, nil
}

func (h *Handler) listHistory(ctx context.Context, in *listHistoryInput) (any, error) {
	return historyOutput(h.historyPage(ctx, in.filter()))
}

func (h *Handler) listHistoryByQuota(ctx context.Context, in *listHistoryInput) (any, error) {
	return historyOutput(h.quotaHistoryPage(ctx, in.filter()))
}

func (in *listHistoryInput) filter() *driver.HistoryInput {
	return &driver.HistoryInput{
		ServiceCode:      in.ServiceCode,
		QuotaCode:        in.QuotaCode,
		Status:           driver.Status(in.Status),
		RequestedAtLevel: in.QuotaRequestedAtLevel,
		Page:             in.page(),
	}
}

func historyOutput(reqs []driver.ChangeRequest, next string, err error) (any, error) {
	if err != nil {
		return nil, err
	}

	return &listHistoryOutput{RequestedQuotas: convert(reqs, toWireRequest), NextToken: next}, nil
}

func toWireRequest(cr *driver.ChangeRequest) requestedQuota {
	return requestedQuota{
		ID:                    cr.ID,
		CaseID:                cr.CaseID,
		ServiceCode:           cr.ServiceCode,
		ServiceName:           cr.ServiceName,
		QuotaArn:              cr.QuotaARN,
		QuotaCode:             cr.QuotaCode,
		QuotaName:             cr.QuotaName,
		DesiredValue:          cr.DesiredValue,
		Status:                string(cr.Status),
		Unit:                  cr.Unit,
		GlobalQuota:           cr.GlobalQuota,
		Created:               epoch(cr.Created),
		LastUpdated:           epoch(cr.LastUpdated),
		Requester:             cr.Requester,
		QuotaRequestedAtLevel: cr.RequestedAtLevel,
		QuotaContext:          contextToWire(cr.Context),
	}
}

func epoch(t time.Time) float64 {
	return float64(t.UnixMilli()) / millisPerSecond
}
