package servicequotas

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// ManualReview is the review delay that leaves every request PENDING until
// ResolveRequest decides it.
const ManualReview time.Duration = -1

const (
	arnPrefix = "arn:"
	// arnColons is the number of colons before the resource part of an ARN.
	arnColons = 5
)

// changeRecord is a stored request and its pending decision.
type changeRecord struct {
	driver.ChangeRequest

	// ReviewAt is when Outcome takes effect. Zero means the request waits for
	// ResolveRequest.
	ReviewAt time.Time `json:"reviewAt,omitzero"`
	// Outcome is the status the review ends in.
	Outcome driver.Status `json:"outcome,omitempty"`
}

// open reports whether the request is still undecided.
func (c *changeRecord) open() bool {
	return c.Status == driver.StatusPending || c.Status == driver.StatusCaseOpened
}

func (c *changeRecord) due(now time.Time) bool {
	return c.open() && !c.ReviewAt.IsZero() && !now.Before(c.ReviewAt)
}

// requester is the JSON document AWS returns as the Requester string.
type requester struct {
	AccountID string `json:"accountId"`
	CallerARN string `json:"callerArn"`
}

// SetReviewDelay sets how long a new request stays PENDING before it is
// decided. The default decides it as soon as it is recorded, or after a short
// window under AsyncSettle. ManualReview leaves requests PENDING until
// ResolveRequest is called. Requests already recorded keep the delay they were
// made with.
func (m *Mock) SetReviewDelay(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.reviewDelay = &d
}

// RequestServiceQuotaIncrease records a request for an account-level increase
// and returns it as recorded, PENDING. By default it is approved at once, so
// the new value is already applied when the call returns.
func (m *Mock) RequestServiceQuotaIncrease(
	ctx context.Context, serviceCode, quotaCode string, desired float64,
) (*driver.ChangeRequest, error) {
	return m.RequestServiceQuotaIncreaseWithOptions(ctx, &driver.IncreaseInput{
		ServiceCode: serviceCode, QuotaCode: quotaCode, DesiredValue: &desired,
	})
}

// RequestServiceQuotaIncreaseWithOptions records an increase request, for the
// account or one resource, and returns it as recorded, PENDING.
//
//cloudemu:name RequestServiceQuotaIncrease
func (m *Mock) RequestServiceQuotaIncreaseWithOptions(
	ctx context.Context, in *driver.IncreaseInput,
) (*driver.ChangeRequest, error) {
	in = orZero(in)

	if err := validate(serviceCode(in.ServiceCode), quotaCode(in.QuotaCode), desiredValue(in.DesiredValue)); err != nil {
		return nil, err
	}

	who := ""

	if in.CallerARN != "" {
		doc, err := json.Marshal(requester{AccountID: m.opts.AccountID, CallerARN: in.CallerARN})
		if err != nil {
			return nil, err
		}

		who = string(doc)
	}

	m.settle(ctx)

	cr, err := m.record(in, who)
	if err != nil {
		return nil, err
	}

	m.settle(ctx)

	return cr, nil
}

// record checks an increase against the applied value and stores it.
func (m *Mock) record(in *driver.IncreaseInput, who string) (*driver.ChangeRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	account, err := m.adjustable(in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	q, err := m.appliedTo(&account, in.ContextID)
	if err != nil {
		return nil, err
	}

	if *in.DesiredValue <= q.Value {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"desired value %v must exceed the applied quota value %v", *in.DesiredValue, q.Value)
	}

	if m.hasOpenRequest(q) {
		return nil, cerrors.New(cerrors.AlreadyExists, "Only one open service quota increase request is allowed per quota.")
	}

	now := m.opts.Clock.Now().UTC()

	rec := changeRecord{
		ChangeRequest: driver.ChangeRequest{
			ID:               idgen.UUID(),
			QuotaARN:         q.ARN,
			ServiceCode:      q.ServiceCode,
			ServiceName:      q.ServiceName,
			QuotaCode:        q.QuotaCode,
			QuotaName:        q.QuotaName,
			Unit:             q.Unit,
			DesiredValue:     *in.DesiredValue,
			Status:           driver.StatusPending,
			GlobalQuota:      q.GlobalQuota,
			Created:          now,
			LastUpdated:      now,
			Requester:        who,
			RequestedAtLevel: q.AppliedAtLevel,
			Context:          q.Context,
		},
		Outcome: reviewOutcome(in, q.AppliedAtLevel),
	}

	if delay := m.delay(); delay >= 0 {
		rec.ReviewAt = now.Add(delay)
	}

	m.requests = append(m.requests, rec)

	return &rec.ChangeRequest, nil
}

// delay returns how long a new request stays under review. The caller holds mu.
func (m *Mock) delay() time.Duration {
	if m.reviewDelay != nil {
		return *m.reviewDelay
	}

	return m.opts.SettleDuration(settle.DefaultQuotaReviewSettle)
}

// hasOpenRequest reports whether an undecided request exists for q and its
// context. The caller holds mu.
func (m *Mock) hasOpenRequest(q *driver.Quota) bool {
	return slices.ContainsFunc(m.requests, func(rec changeRecord) bool {
		return rec.open() && rec.ServiceCode == q.ServiceCode && rec.QuotaCode == q.QuotaCode && rec.Context.ID == q.Context.ID
	})
}

// reviewOutcome decides how the review of a new request ends.
func reviewOutcome(in *driver.IncreaseInput, appliedAt string) driver.Status {
	switch {
	case appliedAt == driver.LevelResource && !isARN(in.ContextID):
		return driver.StatusInvalidRequest
	case in.NoSupportCase:
		return driver.StatusNotApproved
	default:
		return driver.StatusApproved
	}
}

func isARN(s string) bool {
	return strings.HasPrefix(s, arnPrefix) && strings.Count(s, ":") >= arnColons
}

// settle decides every request whose review is due and reports the changes. The
// caller does not hold mu.
func (m *Mock) settle(ctx context.Context) bool {
	now := m.opts.Clock.Now()
	due := func(rec changeRecord) bool { return rec.due(now) }

	m.mu.RLock()
	found := slices.ContainsFunc(m.requests, due)
	m.mu.RUnlock()

	if !found {
		return false
	}

	changed := m.decideDue(now)
	m.report(ctx, changed...)

	return len(changed) > 0
}

// decideDue ends the reviews that are due, oldest first.
func (m *Mock) decideDue(now time.Time) []driver.ChangeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	var changed []driver.ChangeRequest

	for i := range m.requests {
		if rec := &m.requests[i]; rec.due(now) {
			m.decide(rec, rec.Outcome, now)
			changed = append(changed, rec.ChangeRequest)
		}
	}

	return changed
}

// decide moves rec to status and applies the new value when that status is an
// approval. The caller holds mu.
func (m *Mock) decide(rec *changeRecord, status driver.Status, now time.Time) {
	rec.Status = status
	rec.LastUpdated = now.UTC()

	if status != driver.StatusApproved {
		return
	}

	k := quotaKey(rec.ServiceCode, rec.QuotaCode)

	if rec.RequestedAtLevel != driver.LevelResource {
		m.applyValue(k, rec.DesiredValue)

		return
	}

	if m.resources[k] == nil {
		m.resources[k] = map[string]float64{}
	}

	m.resources[k][rec.Context.ID] = rec.DesiredValue
}

// Tick decides the requests whose review is due, so a status change is
// published without waiting for a read. It reports whether anything changed.
func (m *Mock) Tick(ctx context.Context, _ time.Time) bool {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return m.settle(ctx)
}

// finalStatuses are the statuses a review can end in.
func finalStatuses() []driver.Status {
	return []driver.Status{
		driver.StatusApproved, driver.StatusDenied, driver.StatusCaseClosed, driver.StatusNotApproved, driver.StatusInvalidRequest,
	}
}

// ResolveRequest ends the review of an open request with a final status.
// StatusApproved applies the desired value. It is how a Go caller decides the
// outcome of a request, typically with the ManualReview delay, and no operation
// of the API.
func (m *Mock) ResolveRequest(ctx context.Context, id string, status driver.Status) (*driver.ChangeRequest, error) {
	if err := validate(requestID(id)); err != nil {
		return nil, err
	}

	if !slices.Contains(finalStatuses(), status) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "%q is not a final request status", status)
	}

	return m.updateOpen(ctx, id, func(rec *changeRecord, now time.Time) error {
		m.decide(rec, status, now)

		return nil
	})
}

// CreateSupportCase opens a support case for a PENDING request and moves it to
// CASE_OPENED. The review still ends when its delay elapses.
func (m *Mock) CreateSupportCase(ctx context.Context, id string) (*driver.ChangeRequest, error) {
	if err := validate(requestID(id)); err != nil {
		return nil, err
	}

	return m.updateOpen(ctx, id, func(rec *changeRecord, now time.Time) error {
		if rec.Status == driver.StatusCaseOpened {
			return cerrors.Newf(cerrors.AlreadyExists, "a support case already exists for request %s", id)
		}

		rec.CaseID = "case-" + rec.ID
		// With a case open, support can approve what could not be approved alone.
		if rec.Outcome == driver.StatusNotApproved {
			rec.Outcome = driver.StatusApproved
		}

		m.decide(rec, driver.StatusCaseOpened, now)

		return nil
	})
}

// updateOpen applies fn to an open request and reports the status change.
func (m *Mock) updateOpen(
	ctx context.Context, id string, fn func(rec *changeRecord, now time.Time) error,
) (*driver.ChangeRequest, error) {
	m.settle(ctx)

	cr, err := m.changeOpen(id, fn)
	if err != nil {
		return nil, err
	}

	m.report(ctx, *cr)

	return cr, nil
}

func (m *Mock) changeOpen(id string, fn func(rec *changeRecord, now time.Time) error) (*driver.ChangeRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, err := m.find(id)
	if err != nil {
		return nil, err
	}

	if !rec.open() {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"quota increase request %s is %s and can no longer change", id, rec.Status)
	}

	if err := fn(rec, m.opts.Clock.Now()); err != nil {
		return nil, err
	}

	out := rec.ChangeRequest

	return &out, nil
}

// find returns the stored request with this id. The caller holds mu.
func (m *Mock) find(id string) (*changeRecord, error) {
	for i := range m.requests {
		if m.requests[i].ID == id {
			return &m.requests[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "no quota increase request with ID %s", id)
}

// GetRequestedServiceQuotaChange returns one request by its id.
func (m *Mock) GetRequestedServiceQuotaChange(ctx context.Context, id string) (*driver.ChangeRequest, error) {
	if err := validate(requestID(id)); err != nil {
		return nil, err
	}

	m.settle(ctx)

	m.mu.RLock()
	defer m.mu.RUnlock()

	rec, err := m.find(id)
	if err != nil {
		return nil, err
	}

	out := rec.ChangeRequest

	return &out, nil
}

// ListRequestedServiceQuotaChangeHistory returns the account-level requests,
// newest first, of one service and quota; an empty code takes every one.
func (m *Mock) ListRequestedServiceQuotaChangeHistory(
	ctx context.Context, serviceCode, quotaCode string,
) ([]driver.ChangeRequest, error) {
	out, _, err := m.history(ctx, &driver.HistoryInput{ServiceCode: serviceCode, QuotaCode: quotaCode})

	return out, err
}

// ListRequestedServiceQuotaChangeHistoryPage returns one page of the requests,
// newest first, filtered by service, status and level.
//
//cloudemu:name ListRequestedServiceQuotaChangeHistory
func (m *Mock) ListRequestedServiceQuotaChangeHistoryPage(
	ctx context.Context, in *driver.HistoryInput,
) (reqs []driver.ChangeRequest, next string, err error) {
	filter := *orZero(in)
	filter.QuotaCode = ""

	return m.historyPage(ctx, &filter, optional(serviceCode(filter.ServiceCode)))
}

// ListRequestedServiceQuotaChangeHistoryByQuota returns one page of the
// requests for one quota, newest first, filtered by status and level.
func (m *Mock) ListRequestedServiceQuotaChangeHistoryByQuota(
	ctx context.Context, in *driver.HistoryInput,
) (reqs []driver.ChangeRequest, next string, err error) {
	in = orZero(in)

	return m.historyPage(ctx, in, serviceCode(in.ServiceCode), quotaCode(in.QuotaCode))
}

// historyPage checks the codes of in and its other members, and returns the
// page it asks for.
func (m *Mock) historyPage(
	ctx context.Context, in *driver.HistoryInput, codes ...constraint,
) (reqs []driver.ChangeRequest, next string, err error) {
	err = validate(slices.Concat(codes, []constraint{
		requestStatus(in.Status), level("quotaRequestedAtLevel", in.RequestedAtLevel), pageSize(&in.Page),
	})...)
	if err != nil {
		return nil, "", err
	}

	all, positions, err := m.history(ctx, in)
	if err != nil {
		return nil, "", err
	}

	return pageOf(all, func(i int) []string { return []string{pagination.IntPosition(positions[i])} }, pagination.Descending, &in.Page)
}

// history returns the requests in selects, newest first, and where each one is
// in the order they were made. An empty code takes every one.
func (m *Mock) history(
	ctx context.Context, in *driver.HistoryInput,
) (reqs []driver.ChangeRequest, positions []int64, err error) {
	err = validate(optional(serviceCode(in.ServiceCode)), optional(quotaCode(in.QuotaCode)))
	if err != nil {
		return nil, nil, err
	}

	m.settle(ctx)

	m.mu.RLock()
	defer m.mu.RUnlock()

	err = m.knownService(in.ServiceCode)
	if err != nil {
		return nil, nil, err
	}

	if in.ServiceCode != "" && in.QuotaCode != "" {
		if _, err = m.quota(in.ServiceCode, in.QuotaCode); err != nil {
			return nil, nil, err
		}
	}

	for i := len(m.requests) - 1; i >= 0; i-- {
		if cr := &m.requests[i].ChangeRequest; selects(in, cr) {
			reqs = append(reqs, *cr)
			positions = append(positions, int64(i))
		}
	}

	return reqs, positions, nil
}

// selects reports whether cr passes the filters of in. Without a level the
// history has the account-level requests only.
func selects(in *driver.HistoryInput, cr *driver.ChangeRequest) bool {
	wantResource := in.RequestedAtLevel == driver.LevelResource
	isResource := cr.RequestedAtLevel == driver.LevelResource

	return (in.ServiceCode == "" || cr.ServiceCode == in.ServiceCode) &&
		(in.QuotaCode == "" || cr.QuotaCode == in.QuotaCode) &&
		(in.Status == "" || cr.Status == in.Status) &&
		(in.RequestedAtLevel == driver.LevelAll || wantResource == isResource)
}
