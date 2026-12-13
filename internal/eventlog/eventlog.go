// Package eventlog is a bounded, time-ordered event timeline with the
// DescribeEvents query semantics shared by the AWS services that expose one
// (RDS, ElastiCache): a drop-oldest cap, a retention window, StartTime/EndTime/
// Duration window resolution, opaque Marker paging and MaxRecords limits.
package eventlog

import (
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Config holds the per-service limits of a Log.
type Config struct {
	// Cap bounds the timeline; the oldest event is dropped first once full.
	Cap int
	// Retention is how far back a query can see.
	Retention time.Duration
	// DefaultWindowMinutes is the window when neither Duration nor StartTime is given.
	DefaultWindowMinutes int
	// MaxDurationMinutes is the largest accepted Duration.
	MaxDurationMinutes int
	// MinRecords, MaxRecords and DefaultRecords bound the MaxRecords parameter.
	MinRecords     int
	MaxRecords     int
	DefaultRecords int
	// MarkerPrefix is prepended to the offset before it is base64 encoded, so a
	// Marker from one service is rejected by another.
	MarkerPrefix string
}

// Query is the window and paging part of a DescribeEvents request. Zero values
// mean "not supplied".
type Query struct {
	StartTime time.Time
	EndTime   time.Time
	// Duration is the window length in minutes ending at EndTime (or now).
	Duration   int
	MaxRecords int
	Marker     string
}

// Log is a concurrency-safe event timeline of E. date extracts an event's time.
type Log[E any] struct {
	mu     sync.Mutex
	cfg    Config
	date   func(*E) time.Time
	events []E
}

// New returns an empty Log.
func New[E any](cfg Config, date func(*E) time.Time) *Log[E] {
	return &Log[E]{cfg: cfg, date: date}
}

// Append adds an event, dropping the oldest ones beyond the cap.
func (l *Log[E]) Append(ev E) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.events = append(l.events, ev)
	if over := len(l.events) - l.cfg.Cap; over > 0 {
		l.events = slices.Clone(l.events[over:])
	}
}

// Entries returns a copy of the whole timeline, oldest first.
func (l *Log[E]) Entries() []E {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.events)
}

// Replace swaps the timeline for events (restore), trimmed to the cap.
func (l *Log[E]) Replace(events []E) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if over := len(events) - l.cfg.Cap; over > 0 {
		events = events[over:]
	}

	l.events = slices.Clone(events)
}

// Validate applies the documented query constraints. Failures are
// InvalidArgument errors.
func (l *Log[E]) Validate(q *Query) error {
	c := &l.cfg

	if q.MaxRecords != 0 && (q.MaxRecords < c.MinRecords || q.MaxRecords > c.MaxRecords) {
		return cerrors.Newf(cerrors.InvalidArgument, "MaxRecords must be between %d and %d", c.MinRecords, c.MaxRecords)
	}

	if q.Duration < 0 || q.Duration > c.MaxDurationMinutes {
		return cerrors.Newf(cerrors.InvalidArgument, "Duration must be between 0 and %d minutes", c.MaxDurationMinutes)
	}

	if !q.StartTime.IsZero() && !q.EndTime.IsZero() && q.StartTime.After(q.EndTime) {
		return cerrors.New(cerrors.InvalidArgument, "StartTime must be before EndTime")
	}

	return nil
}

// Query returns the events inside the resolved window for which match is true,
// oldest first, with the next-page Marker ("" on the last page). Each event is
// passed through clone before it is handed out. An explicit StartTime overrides
// Duration, and nothing older than the retention is returned.
//
//nolint:gocritic // the three results are positional by design.
func (l *Log[E]) Query(now time.Time, q *Query, match func(*E) bool, clone func(E) E) ([]E, string, error) {
	if err := l.Validate(q); err != nil {
		return nil, "", err
	}

	limit := q.MaxRecords
	if limit == 0 {
		limit = l.cfg.DefaultRecords
	}

	offset, err := l.decodeMarker(q.Marker)
	if err != nil {
		return nil, "", err
	}

	start, end := l.window(now.UTC(), q)

	l.mu.Lock()
	matched := make([]E, 0)

	for i := range l.events {
		ev := &l.events[i]
		if d := l.date(ev); d.Before(start) || d.After(end) {
			continue
		}

		if match == nil || match(ev) {
			matched = append(matched, clone(*ev))
		}
	}
	l.mu.Unlock()

	offset = min(offset, len(matched))

	matched = matched[offset:]
	if len(matched) <= limit {
		return matched, "", nil
	}

	return matched[:limit], l.encodeMarker(offset + limit), nil
}

func (l *Log[E]) window(now time.Time, q *Query) (start, end time.Time) {
	end = q.EndTime
	if end.IsZero() {
		end = now
	}

	start = q.StartTime
	if start.IsZero() {
		minutes := q.Duration
		if minutes == 0 {
			minutes = l.cfg.DefaultWindowMinutes
		}

		start = end.Add(-time.Duration(minutes) * time.Minute)
	}

	if floor := now.Add(-l.cfg.Retention); start.Before(floor) {
		start = floor
	}

	return start, end
}

func (l *Log[E]) encodeMarker(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(l.cfg.MarkerPrefix + strconv.Itoa(offset)))
}

func (l *Log[E]) decodeMarker(marker string) (int, error) {
	if marker == "" {
		return 0, nil
	}

	raw, err := base64.StdEncoding.DecodeString(marker)
	if err != nil || !strings.HasPrefix(string(raw), l.cfg.MarkerPrefix) {
		return 0, cerrors.New(cerrors.InvalidArgument, "Invalid Marker")
	}

	n, err := strconv.Atoi(strings.TrimPrefix(string(raw), l.cfg.MarkerPrefix))
	if err != nil || n < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "Invalid Marker")
	}

	return n, nil
}
