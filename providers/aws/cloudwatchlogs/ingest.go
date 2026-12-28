package cloudwatchlogs

import (
	"context"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// PutLogEvents ingest window and batch limits, per the API reference.
const (
	// putLogEventsMaxAge: events older than 14 days are rejected.
	putLogEventsMaxAge = 14 * 24 * time.Hour
	// putLogEventsMaxFuture: events more than 2 hours in the future are rejected.
	putLogEventsMaxFuture = 2 * time.Hour
	// putLogEventsMaxBatchSpan: the accepted events of one batch cannot span
	// more than 24 hours, otherwise the whole call fails.
	putLogEventsMaxBatchSpan = 24 * time.Hour
)

// sequenceTokenPrefix gives nextSequenceToken the 56-digit shape AWS returns;
// the per-stream upload count fills the low 16 digits.
const sequenceTokenPrefix = "4953670125153982633102568327403296938495"

// PutLogEventsWithResult writes a batch to a stream the way CloudWatch Logs
// does. A batch that is out of order, too large, or whose accepted events span
// more than 24 hours fails as a whole. Otherwise events older than 14 days or
// older than the group's retention, and events more than 2 hours in the
// future, are dropped and reported in Rejected while the rest are stored.
func (m *Mock) PutLogEventsWithResult(
	ctx context.Context, groupName, streamName string, events []driver.LogEvent,
) (*driver.PutLogEventsResult, error) {
	g, ok := m.groups.Get(groupName)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "log group %q not found", groupName)
	}

	if !g.streams.Has(streamName) {
		return nil, errNoStream(groupName, streamName)
	}

	if len(events) == 0 {
		return nil, errors.New(errors.InvalidArgument, "logEvents cannot be empty")
	}

	if err := validatePutLogEventsBatch(events); err != nil {
		return nil, err
	}

	m.purgeExpired(groupName, g)

	accepted, rejected := m.ingestWindow(events, g.info.RetentionDays)
	// Data protection masks at ingest, so every egress (reads, Insights,
	// metric filters, subscriptions, exports) sees the masked text.
	accepted = m.maskEvents(g, accepted)

	if len(accepted) > 0 &&
		accepted[len(accepted)-1].Timestamp.Sub(accepted[0].Timestamp) > putLogEventsMaxBatchSpan {
		return nil, errors.New(errors.InvalidArgument,
			"the log events in a single PutLogEvents request cannot span more than 24 hours")
	}

	token, err := m.storeEvents(ctx, g, streamName, accepted)
	if err != nil {
		return nil, err
	}

	return &driver.PutLogEventsResult{NextSequenceToken: token, Rejected: rejected}, nil
}

func errNoStream(groupName, streamName string) error {
	return errors.Newf(errors.NotFound, "log stream %q not found in group %q", streamName, groupName)
}

// validatePutLogEventsBatch applies the checks that fail a whole batch before
// any event is stored: the size limits and chronological order.
func validatePutLogEventsBatch(events []driver.LogEvent) error {
	if err := validatePutLogEventsSize(events); err != nil {
		return err
	}

	for i := 1; i < len(events); i++ {
		if events[i].Timestamp.Before(events[i-1].Timestamp) {
			return errors.New(errors.InvalidArgument,
				"log events in a single PutLogEvents request must be in chronological order")
		}
	}

	return nil
}

// ingestWindow splits a chronological batch into the events CloudWatch Logs
// keeps and a report of the ones it drops. Rejected events are always a prefix
// (too old or past retention) and a suffix (too far in the future), so the
// kept events are the slice between them. rejected is nil when nothing was
// dropped.
func (m *Mock) ingestWindow(events []driver.LogEvent, retentionDays int) ([]driver.LogEvent, *driver.RejectedLogEventsInfo) {
	now := m.opts.Clock.Now()

	tooOld := countBefore(events, now.Add(-putLogEventsMaxAge))
	expired := countBefore(events, m.retentionCutoff(retentionDays))
	tooNew := firstAfter(events, now.Add(putLogEventsMaxFuture))

	start := max(tooOld, expired)
	end := max(tooNew, start)

	if start == 0 && end == len(events) {
		return events, nil
	}

	info := &driver.RejectedLogEventsInfo{}

	if tooOld > 0 {
		info.TooOldLogEventEndIndex = &tooOld
	}

	if expired > 0 {
		info.ExpiredLogEventEndIndex = &expired
	}

	if tooNew < len(events) {
		info.TooNewLogEventStartIndex = &tooNew
	}

	return events[start:end], info
}

// countBefore returns how many leading events of a chronological batch are
// older than cutoff. A zero cutoff matches nothing.
func countBefore(events []driver.LogEvent, cutoff time.Time) int {
	if cutoff.IsZero() {
		return 0
	}

	n := 0
	for n < len(events) && events[n].Timestamp.Before(cutoff) {
		n++
	}

	return n
}

// firstAfter returns the index of the first event of the trailing run newer
// than cutoff, or len(events) when there is none.
func firstAfter(events []driver.LogEvent, cutoff time.Time) int {
	i := len(events)
	for i > 0 && events[i-1].Timestamp.After(cutoff) {
		i--
	}

	return i
}

// appendEvents adds a chronological batch to the clone s and returns the
// stream's next sequence token. CloudWatch Logs returns events in timestamp
// order regardless of the order they were ingested, so the events stay
// sorted: a batch that starts at or after the newest stored event is
// appended past the length every published copy sees; any other batch is
// merged into a new array, so a reader of the old stream never sees its
// events move. The sort is stable, so equal timestamps keep ingestion order.
func (s *logStream) appendEvents(batch []driver.LogEvent) string {
	s.uploads++
	token := fmt.Sprintf("%s%016d", sequenceTokenPrefix, s.uploads)

	if len(batch) == 0 {
		return token
	}

	if n := len(s.events); n > 0 && batch[0].Timestamp.Before(s.events[n-1].Timestamp) {
		merged := make([]driver.LogEvent, 0, n+len(batch))
		merged = append(append(merged, s.events...), batch...)
		sortLogEventsAscending(merged)
		s.events = merged
	} else {
		s.events = append(s.events, batch...)
	}

	// batch is chronological, so its first element is the earliest timestamp
	// and the last its latest.
	if s.info.FirstEvent == "" {
		s.info.FirstEvent = batch[0].Timestamp.UTC().Format(time.RFC3339)
	}

	s.info.LastEvent = batch[len(batch)-1].Timestamp.UTC().Format(time.RFC3339)

	return token
}

// storeEvents appends accepted events to the stream, updates the group's
// counters, and runs metric filters, subscriptions and Live Tail. It returns the
// stream's next sequence token. Every upload, even one whose events were all
// rejected, advances the token.
func (m *Mock) storeEvents(
	ctx context.Context, g *logGroup, streamName string, events []driver.LogEvent,
) (string, error) {
	ingestedAt := m.opts.Clock.Now().UTC()

	copied := make([]driver.LogEvent, len(events))

	var totalBytes int64

	for i := range events {
		copied[i] = events[i]
		copied[i].IngestionTime = ingestedAt
		totalBytes += int64(len(events[i].Message))
	}

	// The stream store's lock is released before cross-service delivery
	// (metric filters, subscription filters) so a delivered handler that
	// writes back into CloudWatch Logs, re-entering PutLogEvents, cannot
	// deadlock on it.
	var token string

	found, _ := g.streams.Mutate(streamName, func(cur **logStream) error {
		token = (*cur).appendEvents(copied)

		return nil
	})
	if !found {
		return "", errNoStream(g.info.Name, streamName)
	}

	if len(copied) == 0 {
		return token, nil
	}

	groupName := g.info.Name

	m.groups.Update(groupName, func(lg *logGroup) *logGroup {
		lg.info.StoredBytes += totalBytes
		return lg
	})

	dims := map[string]string{"LogGroupName": groupName}
	m.emitMetric(ctx, "IncomingLogEvents", float64(len(events)), "Count", dims)
	m.emitMetric(ctx, "IncomingBytes", float64(totalBytes), "Bytes", dims)

	m.evaluateMetricFilters(ctx, g, events)
	m.deliverToSubscriptions(ctx, g, streamName, copied)
	m.publishLiveTail(groupName, streamName, copied)

	return token, nil
}
