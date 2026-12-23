package quota

import (
	"context"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// Status values for a requested quota increase, mirroring AWS Service Quotas.
const (
	// StatusPending is the initial status of a newly requested increase.
	StatusPending = "PENDING"
	// StatusCaseOpened indicates a support case was opened for the request.
	StatusCaseOpened = "CASE_OPENED"
	// StatusApproved indicates the requested increase was approved.
	StatusApproved = "APPROVED"
	// StatusDenied indicates the requested increase was denied.
	StatusDenied = "DENIED"
	// StatusCaseClosed indicates the support case of the request was closed.
	StatusCaseClosed = "CASE_CLOSED"
	// StatusNotApproved indicates the request could not be approved without a
	// support case.
	StatusNotApproved = "NOT_APPROVED"
	// StatusInvalidRequest indicates the resource ARN of a resource-level request
	// is invalid.
	StatusInvalidRequest = "INVALID_REQUEST"
)

// ManualReview is the review delay that leaves every request PENDING until
// ResolveRequest decides it.
const ManualReview time.Duration = -1

const (
	arnPrefix = "arn:"
	// arnColons is the number of colons before the resource part of an ARN.
	arnColons = 5
)

// ChangeRequest records a requested quota increase and its lifecycle.
type ChangeRequest struct {
	ID           string
	ServiceCode  string
	ServiceName  string
	QuotaCode    string
	QuotaName    string
	Unit         string
	DesiredValue float64
	Status       string
	GlobalQuota  bool
	Created      time.Time
	LastUpdated  time.Time
	// CaseID is the support case of the request, empty when none was opened.
	CaseID string
	// Requester identifies who made the request, in the form the caller supplied.
	Requester string
	// RequestedAtLevel is LevelAccount or LevelResource.
	RequestedAtLevel string
	// Context is set for a resource-level quota.
	Context Context
}

// changeRecord is a stored request and its pending decision.
type changeRecord struct {
	ChangeRequest

	// ReviewAt is when Outcome takes effect. Zero means the request waits for
	// ResolveRequest.
	ReviewAt time.Time
	// Outcome is the status the review ends in.
	Outcome string
}

// open reports whether the request is still undecided.
func (c *changeRecord) open() bool {
	return c.Status == StatusPending || c.Status == StatusCaseOpened
}

// IncreaseInput describes an increase to request.
type IncreaseInput struct {
	ServiceCode  string
	QuotaCode    string
	DesiredValue float64
	// ContextID is the ARN of the resource the increase is for. Empty or
	// ContextAll asks for an account-level increase.
	ContextID string
	// Requester is stored on the request as is.
	Requester string
	// NoSupportCase refuses a support case. AWS documents that such a request
	// ends NOT_APPROVED.
	NoSupportCase bool
}

// SetReviewDelay sets how long a new request stays PENDING before it is
// decided. The default, zero, decides it as soon as it is recorded.
// ManualReview leaves requests PENDING until ResolveRequest is called. Requests
// already recorded keep the delay they were made with.
func (r *Registry) SetReviewDelay(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.reviewDelay = d
}

// OnStatusChange registers fn to run after a request's status changes from
// PENDING. It is called without the registry lock held, so it may call back into
// the registry. Call it before the registry is in use.
func (r *Registry) OnStatusChange(fn func(ctx context.Context, cr ChangeRequest)) {
	r.onStatus = fn
}

// RequestIncrease records an account-level quota increase request and returns
// it as recorded, with status PENDING. The desired value must exceed the
// currently applied value, matching AWS behavior.
func (r *Registry) RequestIncrease(serviceCode, quotaCode string, desired float64) (ChangeRequest, error) {
	return r.Request(context.Background(), &IncreaseInput{
		ServiceCode: serviceCode, QuotaCode: quotaCode, DesiredValue: desired,
	})
}

// Request records a quota increase request and returns it as recorded, with
// status PENDING. The review then runs after the review delay: with the default
// delay of zero the new value is already applied when Request returns.
func (r *Registry) Request(ctx context.Context, in *IncreaseInput) (ChangeRequest, error) {
	r.settle(ctx)

	cr, err := r.record(in)
	if err != nil {
		return ChangeRequest{}, err
	}

	r.settle(ctx)

	return cr, nil
}

func (r *Registry) record(in *IncreaseInput) (ChangeRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	q, applied, err := r.requestTargetLocked(in)
	if err != nil {
		return ChangeRequest{}, err
	}

	if in.DesiredValue <= applied.Value {
		return ChangeRequest{}, cerrors.Newf(cerrors.InvalidArgument,
			"desired value %v must exceed the applied quota value %v", in.DesiredValue, applied.Value)
	}

	for _, rec := range r.requests {
		if rec.open() && rec.ServiceCode == q.ServiceCode && rec.QuotaCode == q.QuotaCode && rec.Context.ID == applied.Context.ID {
			return ChangeRequest{}, cerrors.New(cerrors.AlreadyExists,
				"Only one open service quota increase request is allowed per quota.")
		}
	}

	now := r.clock.Now().UTC()
	rec := &changeRecord{
		ChangeRequest: ChangeRequest{
			ID:               idgen.UUID(),
			ServiceCode:      q.ServiceCode,
			ServiceName:      q.ServiceName,
			QuotaCode:        q.QuotaCode,
			QuotaName:        q.QuotaName,
			Unit:             q.Unit,
			DesiredValue:     in.DesiredValue,
			Status:           StatusPending,
			GlobalQuota:      q.GlobalQuota,
			Created:          now,
			LastUpdated:      now,
			Requester:        in.Requester,
			RequestedAtLevel: applied.AppliedAtLevel,
			Context:          applied.Context,
		},
		Outcome: reviewOutcome(in, applied.AppliedAtLevel),
	}

	if r.reviewDelay >= 0 {
		rec.ReviewAt = now.Add(r.reviewDelay)
	}

	// Newest first, matching ListRequestedServiceQuotaChangeHistory ordering.
	r.requests = append([]*changeRecord{rec}, r.requests...)

	return rec.ChangeRequest, nil
}

// requestTargetLocked resolves the quota an increase is for, and the value
// applied to it now at the requested level.
func (r *Registry) requestTargetLocked(in *IncreaseInput) (q *Quota, applied Quota, err error) {
	q, ok := r.quotas[key(in.ServiceCode, in.QuotaCode)]
	if !ok {
		return nil, Quota{}, notFound(in.ServiceCode, in.QuotaCode)
	}

	if !q.Adjustable {
		return nil, Quota{}, cerrors.Newf(cerrors.InvalidArgument,
			"quota %s/%s is not adjustable", in.ServiceCode, in.QuotaCode)
	}

	applied, err = r.appliedLocked(q, in.ContextID)
	if err != nil {
		return nil, Quota{}, err
	}

	return q, applied, nil
}

// reviewOutcome decides how the review of a new request ends.
func reviewOutcome(in *IncreaseInput, level string) string {
	switch {
	case level == LevelResource && !isARN(in.ContextID):
		return StatusInvalidRequest
	case in.NoSupportCase:
		return StatusNotApproved
	default:
		return StatusApproved
	}
}

func isARN(s string) bool {
	return strings.HasPrefix(s, arnPrefix) && strings.Count(s, ":") >= arnColons
}

// settle decides every request whose review is due.
func (r *Registry) settle(ctx context.Context) bool {
	now := r.clock.Now()

	r.mu.RLock()
	due := r.anyDueLocked(now)
	r.mu.RUnlock()

	if !due {
		return false
	}

	var changed []ChangeRequest

	r.mu.Lock()

	// Oldest first, so the hook sees changes in the order they were requested.
	for i := len(r.requests) - 1; i >= 0; i-- {
		if rec := r.requests[i]; rec.due(now) {
			r.decideLocked(rec, rec.Outcome, now)
			changed = append(changed, rec.ChangeRequest)
		}
	}

	r.mu.Unlock()
	r.notify(ctx, changed...)

	return len(changed) > 0
}

func (r *Registry) anyDueLocked(now time.Time) bool {
	for _, rec := range r.requests {
		if rec.due(now) {
			return true
		}
	}

	return false
}

func (c *changeRecord) due(now time.Time) bool {
	return c.open() && !c.ReviewAt.IsZero() && !now.Before(c.ReviewAt)
}

// decideLocked moves rec to status and applies the new value when that status
// is an approval.
func (r *Registry) decideLocked(rec *changeRecord, status string, now time.Time) {
	rec.Status = status
	rec.LastUpdated = now.UTC()

	if status != StatusApproved {
		return
	}

	k := key(rec.ServiceCode, rec.QuotaCode)

	if rec.RequestedAtLevel != LevelResource {
		if q, ok := r.quotas[k]; ok {
			q.Value = rec.DesiredValue
		}

		return
	}

	if r.resources[k] == nil {
		r.resources[k] = make(map[string]float64)
	}

	r.resources[k][rec.Context.ID] = rec.DesiredValue
}

func (r *Registry) notify(ctx context.Context, changed ...ChangeRequest) {
	if r.onStatus == nil {
		return
	}

	for i := range changed {
		r.onStatus(ctx, changed[i])
	}
}

// Tick decides the requests whose review is due, so a status change is
// published without waiting for a read. It reports whether anything changed.
func (r *Registry) Tick(time.Time) bool {
	return r.settle(context.Background())
}

// ResolveRequest ends the review of an open request with status, one of
// APPROVED, DENIED, CASE_CLOSED, NOT_APPROVED or INVALID_REQUEST. APPROVED
// applies the desired value. It is how a Go caller drives the outcome of a
// request, typically with the ManualReview delay.
func (r *Registry) ResolveRequest(ctx context.Context, id, status string) (ChangeRequest, error) {
	switch status {
	case StatusApproved, StatusDenied, StatusCaseClosed, StatusNotApproved, StatusInvalidRequest:
	default:
		return ChangeRequest{}, cerrors.Newf(cerrors.InvalidArgument, "%q is not a final request status", status)
	}

	return r.updateOpen(ctx, id, func(rec *changeRecord, now time.Time) error {
		r.decideLocked(rec, status, now)

		return nil
	})
}

// OpenSupportCase opens a support case for a PENDING request and moves it to
// CASE_OPENED. The review still ends when its delay elapses.
func (r *Registry) OpenSupportCase(ctx context.Context, id string) (ChangeRequest, error) {
	return r.updateOpen(ctx, id, func(rec *changeRecord, now time.Time) error {
		if rec.Status == StatusCaseOpened {
			return cerrors.Newf(cerrors.AlreadyExists, "a support case already exists for request %s", id)
		}

		rec.CaseID = "case-" + rec.ID
		// With a case open, support can approve what could not be approved alone.
		if rec.Outcome == StatusNotApproved {
			rec.Outcome = StatusApproved
		}

		r.decideLocked(rec, StatusCaseOpened, now)

		return nil
	})
}

// updateOpen applies fn to an open request and publishes the status change.
func (r *Registry) updateOpen(
	ctx context.Context, id string, fn func(rec *changeRecord, now time.Time) error,
) (ChangeRequest, error) {
	r.settle(ctx)

	cr, err := r.updateOpenLocked(id, fn)
	if err != nil {
		return ChangeRequest{}, err
	}

	r.notify(ctx, cr)

	return cr, nil
}

func (r *Registry) updateOpenLocked(id string, fn func(rec *changeRecord, now time.Time) error) (ChangeRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec := r.findLocked(id)
	if rec == nil {
		return ChangeRequest{}, requestNotFound(id)
	}

	if !rec.open() {
		return ChangeRequest{}, cerrors.Newf(cerrors.FailedPrecondition,
			"quota increase request %s is %s and can no longer change", id, rec.Status)
	}

	if err := fn(rec, r.clock.Now()); err != nil {
		return ChangeRequest{}, err
	}

	return rec.ChangeRequest, nil
}

func (r *Registry) findLocked(id string) *changeRecord {
	for _, rec := range r.requests {
		if rec.ID == id {
			return rec
		}
	}

	return nil
}

func requestNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "no quota increase request with ID %s", id)
}

// ChangeRequestByID returns one requested quota change.
func (r *Registry) ChangeRequestByID(id string) (ChangeRequest, error) {
	r.settle(context.Background())

	r.mu.RLock()
	defer r.mu.RUnlock()

	rec := r.findLocked(id)
	if rec == nil {
		return ChangeRequest{}, requestNotFound(id)
	}

	return rec.ChangeRequest, nil
}

// History returns the requested quota changes, newest first. A non-empty
// serviceCode filters to that service; a non-empty quotaCode filters further.
func (r *Registry) History(serviceCode, quotaCode string) []ChangeRequest {
	r.settle(context.Background())

	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]ChangeRequest, 0, len(r.requests))

	for _, rec := range r.requests {
		if (serviceCode == "" || rec.ServiceCode == serviceCode) && (quotaCode == "" || rec.QuotaCode == quotaCode) {
			out = append(out, rec.ChangeRequest)
		}
	}

	return out
}
