package servicequotas

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

const millisPerSecond = 1000

func (h *Handler) requestIncrease(w http.ResponseWriter, r *http.Request) {
	var in requestIncreaseInput
	if !wire.DecodeJSON(w, r, &in) {
		return
	}

	out, err := h.doRequestIncrease(r, &in)
	respond(w, out, err)
}

func (h *Handler) doRequestIncrease(r *http.Request, in *requestIncreaseInput) (any, error) {
	if err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode), desiredValue(in.DesiredValue)); err != nil {
		return nil, err
	}

	who, err := json.Marshal(requester{AccountID: h.accountID, CallerArn: h.identities.Resolve(r).ARN})
	if err != nil {
		return nil, err
	}

	cr, err := h.reg.Request(r.Context(), &quota.IncreaseInput{
		ServiceCode:   in.ServiceCode,
		QuotaCode:     in.QuotaCode,
		DesiredValue:  *in.DesiredValue,
		ContextID:     in.ContextID,
		Requester:     string(who),
		NoSupportCase: in.SupportCaseAllowed != nil && !*in.SupportCaseAllowed,
	})
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: h.toWireRequest(&cr)}, nil
}

func (h *Handler) createSupportCase(w http.ResponseWriter, r *http.Request) {
	var in requestIDInput
	if !wire.DecodeJSON(w, r, &in) {
		return
	}

	out, err := h.doCreateSupportCase(r.Context(), &in)
	respond(w, out, err)
}

func (h *Handler) doCreateSupportCase(ctx context.Context, in *requestIDInput) (any, error) {
	if err := validate(requestID(in.RequestID)); err != nil {
		return nil, err
	}

	if _, err := h.reg.OpenSupportCase(ctx, in.RequestID); err != nil {
		return nil, as(err, cerrors.FailedPrecondition, "InvalidResourceStateException")
	}

	return empty{}, nil
}

func (h *Handler) getRequestedChange(in *requestIDInput) (any, error) {
	if err := validate(requestID(in.RequestID)); err != nil {
		return nil, err
	}

	cr, err := h.reg.ChangeRequestByID(in.RequestID)
	if err != nil {
		return nil, err
	}

	return &requestedQuotaOutput{RequestedQuota: h.toWireRequest(&cr)}, nil
}

func (h *Handler) listHistory(in *listHistoryInput) (any, error) {
	err := validate(optional(serviceCode(in.ServiceCode)), requestStatus(in.Status),
		level("quotaRequestedAtLevel", in.QuotaRequestedAtLevel), in.constraint())
	if err != nil {
		return nil, err
	}

	if in.ServiceCode != "" {
		if err := h.knownService(in.ServiceCode); err != nil {
			return nil, err
		}
	}

	// This operation has no QuotaCode member; the ByQuota one does.
	return h.historyPage(h.reg.History(in.ServiceCode, ""), in)
}

func (h *Handler) listHistoryByQuota(in *listHistoryInput) (any, error) {
	err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode), requestStatus(in.Status),
		level("quotaRequestedAtLevel", in.QuotaRequestedAtLevel), in.constraint())
	if err != nil {
		return nil, err
	}

	if _, err := h.reg.Get(in.ServiceCode, in.QuotaCode); err != nil {
		return nil, err
	}

	return h.historyPage(h.reg.History(in.ServiceCode, in.QuotaCode), in)
}

// historyPage filters requests by status and level, ACCOUNT being the default
// level, and returns the page asked for.
func (h *Handler) historyPage(reqs []quota.ChangeRequest, in *listHistoryInput) (any, error) {
	want := in.QuotaRequestedAtLevel
	if want == "" {
		want = quota.LevelAccount
	}

	kept := make([]quota.ChangeRequest, 0, len(reqs))

	for i := range reqs {
		if (in.Status == "" || reqs[i].Status == in.Status) && (want == quota.LevelAll || reqs[i].RequestedAtLevel == want) {
			kept = append(kept, reqs[i])
		}
	}

	out, next, err := page(kept, &in.pageInput, h.toWireRequest)
	if err != nil {
		return nil, err
	}

	return &listHistoryOutput{RequestedQuotas: out, NextToken: next}, nil
}

func (h *Handler) toWireRequest(cr *quota.ChangeRequest) requestedQuota {
	return requestedQuota{
		ID:                    cr.ID,
		CaseID:                cr.CaseID,
		ServiceCode:           cr.ServiceCode,
		ServiceName:           cr.ServiceName,
		QuotaArn:              h.quotaArn(cr.ServiceCode, cr.QuotaCode),
		QuotaCode:             cr.QuotaCode,
		QuotaName:             cr.QuotaName,
		DesiredValue:          cr.DesiredValue,
		Status:                cr.Status,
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
