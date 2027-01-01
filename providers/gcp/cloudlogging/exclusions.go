package cloudlogging

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// The logging.exclusions resources of a parent are the exclusions of its
// _Default sink, so they live there.

func checkExclusion(e *driver.LogExclusion) error {
	if !sinkNamePattern.MatchString(e.Name) {
		return errors.Newf(errors.InvalidArgument, "Invalid exclusion name: %q", e.Name)
	}

	if e.Filter == "" {
		return errors.New(errors.InvalidArgument, "exclusion filter is required")
	}

	return checkFilter(e.Filter)
}

func exclusionIndex(list []driver.LogExclusion, name string) int {
	return slices.IndexFunc(list, func(e driver.LogExclusion) bool { return e.Name == name })
}

func exclusionNotFound(name string) error {
	return errors.Newf(errors.NotFound, "Exclusion %s does not exist", name)
}

// mutateExclusions edits a parent's exclusion list under the store lock.
func (m *Mock) mutateExclusions(parent string, fn func([]driver.LogExclusion) ([]driver.LogExclusion, error)) error {
	m.ensureDefaultSinks(parent)

	var opErr error

	m.sinks.Update(resourceKey(parent, defaultSinkID), func(s *driver.LogSink) *driver.LogSink {
		next := cloneSink(s)

		list, err := fn(next.Exclusions)
		if err != nil {
			opErr = err
			return s
		}

		next.Exclusions = list

		return next
	})

	return opErr
}

// CreateExclusion adds an exclusion to the parent's _Default sink.
func (m *Mock) CreateExclusion(_ context.Context, parent string, e *driver.LogExclusion) (*driver.LogExclusion, error) {
	if err := checkExclusion(e); err != nil {
		return nil, err
	}

	stored := *e
	stored.CreatedAt = m.opts.Clock.Now().UTC()
	stored.UpdatedAt = stored.CreatedAt

	err := m.mutateExclusions(parent, func(list []driver.LogExclusion) ([]driver.LogExclusion, error) {
		if exclusionIndex(list, stored.Name) >= 0 {
			return nil, errors.Newf(errors.AlreadyExists, "Exclusion %s already exists.", stored.Name)
		}

		if len(list) >= maxSinkExclusions {
			return nil, errors.Newf(errors.InvalidArgument, "A sink can have at most %d exclusions.", maxSinkExclusions)
		}

		return append(list, stored), nil
	})
	if err != nil {
		return nil, err
	}

	return &stored, nil
}

// ListExclusions lists a parent's exclusions.
func (m *Mock) ListExclusions(ctx context.Context, parent string) ([]driver.LogExclusion, error) {
	s, err := m.GetSink(ctx, parent, defaultSinkID)
	if err != nil {
		return nil, err
	}

	return s.Exclusions, nil
}

// GetExclusion returns one exclusion.
func (m *Mock) GetExclusion(ctx context.Context, parent, name string) (*driver.LogExclusion, error) {
	list, err := m.ListExclusions(ctx, parent)
	if err != nil {
		return nil, err
	}

	i := exclusionIndex(list, name)
	if i < 0 {
		return nil, exclusionNotFound(name)
	}

	return &list[i], nil
}

// UpdateExclusion applies a masked update.
func (m *Mock) UpdateExclusion(
	_ context.Context, parent, name string, u *driver.ExclusionUpdate,
) (*driver.LogExclusion, error) {
	if !u.SetDescription && !u.SetFilter && !u.SetDisabled {
		return nil, errors.New(errors.InvalidArgument, "update_mask is required and must name a mutable field")
	}

	var result driver.LogExclusion

	err := m.mutateExclusions(parent, func(list []driver.LogExclusion) ([]driver.LogExclusion, error) {
		i := exclusionIndex(list, name)
		if i < 0 {
			return nil, exclusionNotFound(name)
		}

		next := list[i]
		setIf(u.SetDescription, &next.Description, u.Description)
		setIf(u.SetFilter, &next.Filter, u.Filter)
		setIf(u.SetDisabled, &next.Disabled, u.Disabled)

		if err := checkExclusion(&next); err != nil {
			return nil, err
		}

		next.UpdatedAt = m.opts.Clock.Now().UTC()
		list[i], result = next, next

		return list, nil
	})
	if err != nil {
		return nil, err
	}

	return &result, nil
}

// DeleteExclusion removes an exclusion.
func (m *Mock) DeleteExclusion(_ context.Context, parent, name string) error {
	return m.mutateExclusions(parent, func(list []driver.LogExclusion) ([]driver.LogExclusion, error) {
		i := exclusionIndex(list, name)
		if i < 0 {
			return nil, exclusionNotFound(name)
		}

		return slices.Delete(list, i, i+1), nil
	})
}
