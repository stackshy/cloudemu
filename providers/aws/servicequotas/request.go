package servicequotas

import (
	"context"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// RequestServiceQuotaIncrease records a request to raise a quota. It stays
// PENDING: SetQuotaValue is what applies a new value.
func (m *Mock) RequestServiceQuotaIncrease(
	_ context.Context, serviceCode, quotaCode string, desired float64,
) (*driver.ChangeRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	q, err := m.adjustable(serviceCode, quotaCode)
	if err != nil {
		return nil, err
	}

	if desired <= q.Value {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"desired value %v must exceed the applied quota value %v", desired, q.Value)
	}

	now := m.opts.Clock.Now().UTC()

	cr := driver.ChangeRequest{
		ID:           strconv.Itoa(len(m.requests) + 1),
		QuotaARN:     m.quotaARN(serviceCode, quotaCode),
		ServiceCode:  q.ServiceCode,
		ServiceName:  q.ServiceName,
		QuotaCode:    q.QuotaCode,
		QuotaName:    q.QuotaName,
		Unit:         q.Unit,
		DesiredValue: desired,
		Status:       driver.StatusPending,
		GlobalQuota:  q.GlobalQuota,
		Created:      now,
		LastUpdated:  now,
	}

	m.requests = append(m.requests, cr)

	return &cr, nil
}

// GetRequestedServiceQuotaChange returns one request by its id.
func (m *Mock) GetRequestedServiceQuotaChange(_ context.Context, requestID string) (*driver.ChangeRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	i := slices.IndexFunc(m.requests, func(cr driver.ChangeRequest) bool { return cr.ID == requestID })
	if i < 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "no quota request %s", requestID)
	}

	out := m.requests[i]

	return &out, nil
}

// ListRequestedServiceQuotaChangeHistory returns the requests, newest first,
// of one service and quota; an empty code takes every one.
func (m *Mock) ListRequestedServiceQuotaChangeHistory(
	_ context.Context, serviceCode, quotaCode string,
) ([]driver.ChangeRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.ChangeRequest, 0, len(m.requests))

	for i := len(m.requests) - 1; i >= 0; i-- {
		cr := &m.requests[i]

		if (serviceCode == "" || cr.ServiceCode == serviceCode) && (quotaCode == "" || cr.QuotaCode == quotaCode) {
			out = append(out, *cr)
		}
	}

	return out, nil
}
