package backup

import (
	"context"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func copySelectionOfPoints(in *driver.RecoveryPointSelection) *driver.RecoveryPointSelection {
	if in == nil {
		return nil
	}

	return &driver.RecoveryPointSelection{
		VaultNames:          copyStrings(in.VaultNames),
		ResourceIdentifiers: copyStrings(in.ResourceIdentifiers),
		FromDate:            copyTime(in.FromDate),
		ToDate:              copyTime(in.ToDate),
	}
}

func copyHold(h *driver.LegalHold) *driver.LegalHold {
	out := *h
	out.Selection = copySelectionOfPoints(h.Selection)
	out.CancellationDate = copyTime(h.CancellationDate)
	out.RetainRecordUntil = copyTime(h.RetainRecordUntil)
	out.Tags = copyTags(h.Tags)

	return &out
}

// covers reports whether a hold's selection includes a recovery point. A hold
// without a selection covers all of them.
func covers(s *driver.RecoveryPointSelection, p *driver.RecoveryPoint) bool {
	if s == nil {
		return true
	}

	if len(s.VaultNames) > 0 && !slices.Contains(s.VaultNames, p.BackupVaultName) {
		return false
	}

	if len(s.ResourceIdentifiers) > 0 && !slices.Contains(s.ResourceIdentifiers, p.ResourceArn) {
		return false
	}

	return (s.FromDate == nil || !p.CreationDate.Before(*s.FromDate)) && (s.ToDate == nil || !p.CreationDate.After(*s.ToDate))
}

// held reports whether an active legal hold covers a recovery point.
func (m *Mock) held(p *driver.RecoveryPoint) bool {
	holds := m.holds.SortedValues()

	for i := range holds {
		if holds[i].Status == driver.LegalHoldActive && covers(holds[i].Selection, p) {
			return true
		}
	}

	return false
}

// validateDateRange checks the date range of a selection. It is optional, but
// takes both dates, and neither may be in the future. A zero date is one the
// caller left out.
func validateDateRange(s *driver.RecoveryPointSelection, now time.Time) error {
	if s == nil || (s.FromDate == nil && s.ToDate == nil) {
		return nil
	}

	if s.FromDate == nil || s.ToDate == nil || s.FromDate.IsZero() || s.ToDate.IsZero() {
		return missingParam("DateRange requires FromDate and ToDate")
	}

	if s.ToDate.Before(*s.FromDate) {
		return invalidParam("DateRange ToDate must not be before FromDate")
	}

	if s.ToDate.After(now) {
		return invalidParam("DateRange must not be in the future")
	}

	return nil
}

// CreateLegalHold creates an active hold on the recovery points it selects.
func (m *Mock) CreateLegalHold(_ context.Context, in *driver.LegalHold) (*driver.LegalHold, error) {
	in = orEmpty(in)

	if err := requireParams("Title", in.Title, "Description", in.Description); err != nil {
		return nil, err
	}

	if err := validateDateRange(in.Selection, m.now()); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if in.IdempotencyToken != "" {
		holds := m.holds.SortedValues()
		for i := range holds {
			if holds[i].IdempotencyToken == in.IdempotencyToken {
				return copyHold(&holds[i]), nil
			}
		}
	}

	id := idgen.UUID()
	h := driver.LegalHold{
		ID: id, Arn: m.arn(kindLegalHold, id), Title: in.Title, Description: in.Description, Status: driver.LegalHoldActive,
		Selection: copySelectionOfPoints(in.Selection), IdempotencyToken: in.IdempotencyToken, CreationDate: m.now(), Tags: copyTags(in.Tags),
	}

	m.holds.Set(id, h)

	return copyHold(&h), nil
}

// GetLegalHold returns a hold by id.
func (m *Mock) GetLegalHold(ctx context.Context, id string) (*driver.LegalHold, error) {
	m.sync(ctx)

	h, ok := m.holds.Get(id)
	if !ok {
		return nil, notFound("Legal hold %s not found", id)
	}

	return copyHold(&h), nil
}

// CancelLegalHold releases a hold.
func (m *Mock) CancelLegalHold(ctx context.Context, id, description string, retainRecordInDays *int64) error {
	if err := requireParams("CancelDescription", description); err != nil {
		return err
	}

	if retainRecordInDays != nil && (*retainRecordInDays < 0 || *retainRecordInDays > maxRetentionDays) {
		return invalidParam("RetainRecordInDays must be between 0 and %d", maxRetentionDays)
	}

	m.sync(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()

	h, ok := m.holds.Get(id)
	if !ok {
		return notFound("Legal hold %s not found", id)
	}

	if h.Status != driver.LegalHoldActive {
		return invalidState("Legal hold %s is not active", id)
	}

	now := m.now()
	h.Status = driver.LegalHoldCanceled
	h.CancelDescription = description
	h.CancellationDate = &now

	if retainRecordInDays != nil {
		until := now.Add(time.Duration(*retainRecordInDays) * day)
		h.RetainRecordUntil = &until
	}

	m.holds.Set(id, h)

	return nil
}

// purgeHolds drops canceled holds whose record retention has passed. The caller
// holds m.mu.
func (m *Mock) purgeHolds(now time.Time) {
	holds := m.holds.SortedValues()

	for i := range holds {
		if until := holds[i].RetainRecordUntil; until != nil && !now.Before(*until) {
			m.holds.Delete(holds[i].ID)
		}
	}
}

// ListLegalHolds returns a page of the holds, newest first.
func (m *Mock) ListLegalHolds(ctx context.Context, page driver.Page) (holds []*driver.LegalHold, nextToken string, err error) {
	m.sync(ctx)

	stored := m.holds.SortedValues()
	out := make([]*driver.LegalHold, 0, len(stored))

	for i := range stored {
		out = append(out, copyHold(&stored[i]))
	}

	newestFirst(out, func(h *driver.LegalHold) (time.Time, string) { return h.CreationDate, h.ID })

	return pageOf(out, page)
}

// ListRecoveryPointsByLegalHold returns a page of the recovery points a hold
// covers. A canceled hold covers none.
func (m *Mock) ListRecoveryPointsByLegalHold(
	ctx context.Context, id string, page driver.Page,
) (points []*driver.RecoveryPoint, nextToken string, err error) {
	h, err := m.GetLegalHold(ctx, id)
	if err != nil {
		return nil, "", err
	}

	return pageOf(m.listPoints(func(p *driver.RecoveryPoint) bool {
		return h.Status == driver.LegalHoldActive && covers(h.Selection, p)
	}), page)
}
