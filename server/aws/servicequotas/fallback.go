package servicequotas

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// The operations below have a form with every member of the API in an optional
// interface of the driver. A driver without it answers with the method of
// driver.ServiceQuotas, a list on one page. That method cannot take every
// request: one that sends a member it has no place for, or leaves out a code it
// takes as "every one", is refused and not answered as if it asked for less.

func (h *Handler) appliedQuota(ctx context.Context, in *driver.GetQuotaInput) (*driver.Quota, error) {
	if g, ok := h.sq.(driver.ContextGetter); ok {
		return g.GetServiceQuotaForContext(ctx, in)
	}

	if !accountContext(in.ContextID) {
		return nil, unsupported("ContextId")
	}

	return h.sq.GetServiceQuota(ctx, in.ServiceCode, in.QuotaCode)
}

func (h *Handler) quotasPage(ctx context.Context, in *driver.ListQuotasInput) (quotas []driver.Quota, next string, err error) {
	if p, ok := h.sq.(driver.QuotaPager); ok {
		return p.ListServiceQuotasPage(ctx, in)
	}

	switch {
	case in.QuotaCode != "":
		err = unsupported("QuotaCode")
	case !accountLevel(in.AppliedAtLevel):
		err = unsupported("QuotaAppliedAtLevel " + in.AppliedAtLevel)
	default:
		err = onePage(in.ServiceCode, &in.Page)
	}

	if err != nil {
		return nil, "", err
	}

	quotas, err = h.sq.ListServiceQuotas(ctx, in.ServiceCode)

	return quotas, "", err
}

func (h *Handler) defaultQuotasPage(ctx context.Context, in *driver.ListQuotasInput) (quotas []driver.Quota, next string, err error) {
	if p, ok := h.sq.(driver.QuotaPager); ok {
		return p.ListAWSDefaultServiceQuotasPage(ctx, in)
	}

	err = onePage(in.ServiceCode, &in.Page)
	if err != nil {
		return nil, "", err
	}

	quotas, err = h.sq.ListAWSDefaultServiceQuotas(ctx, in.ServiceCode)

	return quotas, "", err
}

func (h *Handler) increase(ctx context.Context, in *driver.IncreaseInput) (*driver.ChangeRequest, error) {
	if r, ok := h.sq.(driver.IncreaseRequester); ok {
		return r.RequestServiceQuotaIncreaseWithOptions(ctx, in)
	}

	switch {
	case in.DesiredValue == nil:
		return nil, unsupported("a request without DesiredValue")
	case !accountContext(in.ContextID):
		return nil, unsupported("ContextId")
	case in.NoSupportCase:
		return nil, unsupported("SupportCaseAllowed false")
	}

	return h.sq.RequestServiceQuotaIncrease(ctx, in.ServiceCode, in.QuotaCode, *in.DesiredValue)
}

func (h *Handler) historyPage(ctx context.Context, in *driver.HistoryInput) (reqs []driver.ChangeRequest, next string, err error) {
	if p, ok := h.sq.(driver.HistoryPager); ok {
		return p.ListRequestedServiceQuotaChangeHistoryPage(ctx, in)
	}

	return h.wholeHistory(ctx, in, "")
}

func (h *Handler) quotaHistoryPage(ctx context.Context, in *driver.HistoryInput) (reqs []driver.ChangeRequest, next string, err error) {
	if p, ok := h.sq.(driver.HistoryPager); ok {
		return p.ListRequestedServiceQuotaChangeHistoryByQuota(ctx, in)
	}

	// An empty code lists every service or quota in the driver.
	switch "" {
	case in.ServiceCode:
		return nil, "", unsupported("a request without ServiceCode")
	case in.QuotaCode:
		return nil, "", unsupported("a request without QuotaCode")
	}

	return h.wholeHistory(ctx, in, in.QuotaCode)
}

// wholeHistory answers a history with the method that has no filters and pages.
func (h *Handler) wholeHistory(
	ctx context.Context, in *driver.HistoryInput, quotaCode string,
) (reqs []driver.ChangeRequest, next string, err error) {
	switch {
	case in.Status != "":
		err = unsupported("Status")
	case !accountLevel(in.RequestedAtLevel):
		err = unsupported("QuotaRequestedAtLevel " + in.RequestedAtLevel)
	case paged(&in.Page):
		err = unsupported("MaxResults and NextToken")
	}

	if err != nil {
		return nil, "", err
	}

	reqs, err = h.sq.ListRequestedServiceQuotaChangeHistory(ctx, in.ServiceCode, quotaCode)

	return reqs, "", err
}

// onePage refuses a quota list the methods without pages cannot answer. They
// take an empty service code as every service, which the API does not.
func onePage(serviceCode string, p *driver.Page) error {
	switch {
	case serviceCode == "":
		return unsupported("a request without ServiceCode")
	case paged(p):
		return unsupported("MaxResults and NextToken")
	default:
		return nil
	}
}

func paged(p *driver.Page) bool { return p.MaxResults != nil || p.NextToken != "" }

// accountContext reports whether id asks for the account-level value.
func accountContext(id string) bool { return id == "" || id == driver.ContextAll }

// accountLevel reports whether level is the account's, the default of the API.
func accountLevel(level string) bool { return level == "" || level == driver.LevelAccount }
