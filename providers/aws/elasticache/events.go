package elasticache

import (
	"context"
	"slices"
	"time"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// ElastiCache event source types, as DescribeEvents spells them.
const (
	sourceCacheCluster       = "cache-cluster"
	sourceReplicationGroup   = "replication-group"
	sourceSubnetGroup        = "cache-subnet-group"
	sourceParameterGroup     = "cache-parameter-group"
	sourceServerlessCache    = "serverless-cache"
	sourceServerlessSnapshot = "serverless-cache-snapshot"
	sourceUser               = "user"
	sourceUserGroup          = "user-group"

	// eventRetention is how long ElastiCache keeps events (14 days); maxEvents
	// bounds the in-memory log.
	eventRetention = 14 * 24 * time.Hour
	maxEvents      = 5000

	defaultEventWindow = time.Hour
)

// recordEvent appends an event to the log. The caller holds mu.
func (m *Mock) recordEvent(sourceType, sourceID, message string) {
	m.events = append(m.events, cachedriver.Event{
		SourceID: sourceID, SourceType: sourceType, Message: message, Date: m.opts.Clock.Now().UTC(),
	})

	if len(m.events) > maxEvents {
		m.events = slices.Delete(m.events, 0, len(m.events)-maxEvents)
	}
}

// DescribeEvents returns the events matching the filter, oldest first. AWS-only;
// the wire handler reaches it by type assertion.
func (m *Mock) DescribeEvents(_ context.Context, filter *cachedriver.EventFilter) ([]cachedriver.Event, error) {
	f := *filter

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.opts.Clock.Now()
	cutoff := now.Add(-eventRetention)

	switch {
	case f.Window > 0:
		f.Start = now.Add(-f.Window)
	case f.Start.IsZero():
		f.Start = now.Add(-defaultEventWindow)
	}

	out := make([]cachedriver.Event, 0, len(m.events))

	for i := range m.events {
		if eventMatches(&m.events[i], &f, cutoff) {
			out = append(out, m.events[i])
		}
	}

	return out, nil
}

// eventMatches reports whether e is within retention and passes the filter.
func eventMatches(e *cachedriver.Event, f *cachedriver.EventFilter, cutoff time.Time) bool {
	switch {
	case e.Date.Before(cutoff):
		return false
	case f.SourceType != "" && e.SourceType != f.SourceType:
		return false
	case f.SourceID != "" && e.SourceID != f.SourceID:
		return false
	case !f.Start.IsZero() && e.Date.Before(f.Start):
		return false
	case !f.End.IsZero() && e.Date.After(f.End):
		return false
	}

	return true
}
