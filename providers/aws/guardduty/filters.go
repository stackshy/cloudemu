package guardduty

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/guardduty/driver"
)

// copyFilter returns a deep copy of a stored Filter so a reader cannot alias its
// Tags map or FindingCriteria raw block.
//
//nolint:gocritic // hugeParam: takes a value by design to snapshot a copy of stored state.
func copyFilter(f driver.Filter) driver.Filter {
	out := f
	out.Tags = copyTags(f.Tags)
	out.FindingCriteria = copyRaw(f.FindingCriteria)

	return out
}

// filterAction resolves a filter action, defaulting to NOOP as real GuardDuty
// does when the caller omits it.
func filterAction(action string) string {
	if action == "" {
		return driver.FilterActionNoop
	}

	return action
}

const (
	minFilterRank = 1
	maxFilterRank = 100
)

// validFilterAction reports whether a is one of GuardDuty's modeled FilterAction
// enum values.
func validFilterAction(a string) bool {
	return a == driver.FilterActionNoop || a == driver.FilterActionArchive
}

// validFilterRank reports whether rank is within GuardDuty's modeled 1..100 range.
func validFilterRank(rank int32) bool {
	return rank >= minFilterRank && rank <= maxFilterRank
}

// CreateFilter creates a saved-finding filter under a detector, keyed by its
// (unique) name. CreateFilter models only BadRequestException, so a duplicate
// name is rejected with that (not ConflictException). The detector's lock is
// held across the parent check, the duplicate check, and the insert so a
// concurrent DeleteDetector cannot orphan it and two racing creates cannot both
// win.
//
//nolint:gocritic // hugeParam: signature is fixed by the driver.GuardDuty interface (by-value input).
func (m *Mock) CreateFilter(_ context.Context, in driver.CreateFilterInput) (name string, err error) {
	if in.Name == "" {
		return "", badRequest("name is required")
	}

	if len(in.FindingCriteria) == 0 {
		return "", badRequest("findingCriteria is required")
	}

	action := filterAction(in.Action)
	if !validFilterAction(action) {
		return "", badRequest("action %q is invalid", action)
	}

	rank := int32(minFilterRank)
	if in.Rank != nil {
		rank = *in.Rank
	}

	if !validFilterRank(rank) {
		return "", badRequest("rank %d is invalid: must be between %d and %d", rank, minFilterRank, maxFilterRank)
	}

	dd, err := m.getDetector(in.DetectorID)
	if err != nil {
		return "", err
	}

	err = m.editDetector(dd, func(dd *detectorData) error {
		if _, exists := dd.filters[in.Name]; exists {
			return badRequest("A filter with the name %s already exists", in.Name)
		}

		now := m.now()

		dd.filters[in.Name] = driver.Filter{
			Name:            in.Name,
			Action:          action,
			Description:     in.Description,
			Rank:            rank,
			FindingCriteria: copyRaw(in.FindingCriteria),
			Tags:            copyTags(in.Tags),
			CreatedAt:       now,
			UpdatedAt:       now,
		}

		name = in.Name

		return nil
	})

	return name, err
}

// GetFilter returns a deep copy of a stored filter.
func (m *Mock) GetFilter(_ context.Context, detectorID, filterName string) (*driver.Filter, error) {
	dd, err := m.getDetector(detectorID)
	if err != nil {
		return nil, err
	}

	f, ok := dd.filters[filterName]
	if !ok {
		return nil, badRequest("The request is rejected because the input filterName is not found: %s", filterName)
	}

	out := copyFilter(f)

	return &out, nil
}

// UpdateFilter patches a filter's mutable fields. Nil pointers are left
// unchanged; FindingCriteria is replaced only when non-nil.
//
//nolint:gocritic // hugeParam: signature is fixed by the driver.GuardDuty interface (by-value input).
func (m *Mock) UpdateFilter(_ context.Context, in driver.UpdateFilterInput) (name string, err error) {
	if in.Action != nil && !validFilterAction(*in.Action) {
		return "", badRequest("action %q is invalid", *in.Action)
	}

	if in.Rank != nil && !validFilterRank(*in.Rank) {
		return "", badRequest("rank %d is invalid: must be between %d and %d", *in.Rank, minFilterRank, maxFilterRank)
	}

	dd, err := m.getDetector(in.DetectorID)
	if err != nil {
		return "", err
	}

	err = m.editDetector(dd, func(dd *detectorData) error {
		f, ok := dd.filters[in.FilterName]
		if !ok {
			return badRequest("The request is rejected because the input filterName is not found: %s", in.FilterName)
		}

		if in.Action != nil {
			f.Action = *in.Action
		}

		if in.Description != nil {
			f.Description = *in.Description
		}

		if in.Rank != nil {
			f.Rank = *in.Rank
		}

		if in.FindingCriteria != nil {
			f.FindingCriteria = copyRaw(in.FindingCriteria)
		}

		f.UpdatedAt = m.now()
		dd.filters[in.FilterName] = f

		name = in.FilterName

		return nil
	})

	return name, err
}

// DeleteFilter removes a filter from its detector.
func (m *Mock) DeleteFilter(_ context.Context, detectorID, filterName string) error {
	dd, err := m.getDetector(detectorID)
	if err != nil {
		return err
	}

	return m.editDetector(dd, func(dd *detectorData) error {
		if _, ok := dd.filters[filterName]; !ok {
			return badRequest("The request is rejected because the input filterName is not found: %s", filterName)
		}

		delete(dd.filters, filterName)

		return nil
	})
}

// ListFilters lists a detector's filter names, sorted for deterministic output.
func (m *Mock) ListFilters(
	_ context.Context, detectorID string, page driver.Page,
) (names []string, next string, err error) {
	dd, err := m.getDetector(detectorID)
	if err != nil {
		return nil, "", err
	}

	return listChildIDs(dd, dd.filters, page)
}
