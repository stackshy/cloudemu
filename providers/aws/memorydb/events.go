package memorydb

import (
	"context"
	"math"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

const (
	defaultEventMinutes = 60
	// eventRetention is how far back MemoryDB returns events.
	eventRetention = 14 * 24 * time.Hour
	// maxDurationMinutes is the longest look-back a time.Duration can hold.
	maxDurationMinutes = int(math.MaxInt64 / time.Minute)
)

func validSourceType(s string) bool {
	switch s {
	case mdbdriver.SourceTypeNode, mdbdriver.SourceTypeParameterGroup, mdbdriver.SourceTypeSubnetGroup,
		mdbdriver.SourceTypeCluster, mdbdriver.SourceTypeUser, mdbdriver.SourceTypeACL:
		return true
	default:
		return false
	}
}

// DescribeEvents returns the lifecycle events matching the filter, oldest first.
//
//nolint:gocritic // filter is passed by value to match the driver signature.
func (m *Mock) DescribeEvents(_ context.Context, filter mdbdriver.EventFilter) ([]mdbdriver.Event, error) {
	if filter.SourceType != "" && !validSourceType(filter.SourceType) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid SourceType %q", filter.SourceType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	start, end := eventInterval(&filter, m.opts.Clock.Now())
	out := make([]mdbdriver.Event, 0, len(m.events))

	for _, e := range m.events {
		switch {
		case filter.SourceName != "" && e.SourceName != filter.SourceName,
			filter.SourceType != "" && e.SourceType != filter.SourceType,
			e.Date.Before(start), e.Date.After(end):
			continue
		}

		out = append(out, e)
	}

	return out, nil
}

// eventInterval resolves the time range of a filter, bounded to the retention.
func eventInterval(f *mdbdriver.EventFilter, now time.Time) (start, end time.Time) {
	end = f.EndTime
	if end.IsZero() {
		end = now
	}

	start = f.StartTime
	if start.IsZero() {
		mins := f.DurationMinutes
		if mins <= 0 {
			mins = defaultEventMinutes
		}

		start = end.Add(-time.Duration(min(mins, maxDurationMinutes)) * time.Minute)
	}

	if oldest := now.Add(-eventRetention); start.Before(oldest) {
		start = oldest
	}

	return start, end
}
