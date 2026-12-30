package logging

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// PutLogs ingests batches of entries into a custom log — the loggingingestion
// data plane. A SERVICE log is fed by the service that owns it, so ingesting
// into one is refused rather than silently accepted.
func (m *Mock) PutLogs(ctx context.Context, logID string, batches []driver.OCILogEntryBatch) error {
	if err := validateBatches(batches); err != nil {
		return err
	}

	m.mu.Lock()

	rec, ok := m.logs.Get(logID)
	if !ok {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.NotFound, "log %q not found", logID)
	}

	if rec.Log.LogType != LogTypeCustom {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.InvalidArgument,
			"log %q is a %s log; only a %s log accepts PutLogs", logID, rec.Log.LogType, LogTypeCustom)
	}

	if !rec.Log.IsEnabled {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.FailedPrecondition, "log %q is disabled and accepts no entries", logID)
	}

	compartmentID, groupID := rec.Log.CompartmentID, rec.Log.LogGroupID
	count, bytes := m.ingest(logID, batches)
	mon := m.monitoring
	m.mu.Unlock()

	dims := ingestionDims(compartmentID, groupID, logID)
	m.emitMetric(ctx, mon, "IngestedLogEntries", float64(count), dims)
	m.emitMetric(ctx, mon, "IngestedLogBytes", float64(bytes), dims)

	return nil
}

// ingest appends every batch's entries to a log, returning how many entries
// and payload bytes landed. The caller holds mu and has found the log.
func (m *Mock) ingest(logID string, batches []driver.OCILogEntryBatch) (count, bytes int) {
	ingested := m.opts.Clock.Now().UTC()

	var entries []driver.OCILogEntry

	for i := range batches {
		batch := &batches[i]

		for j := range batch.Entries {
			entry := buildEntry(logID, batch, &batch.Entries[j], ingested)
			entries = append(entries, entry)
			bytes += len(entry.Data)
		}
	}

	m.logs.Update(logID, func(rec *logRecord) *logRecord {
		rec.Entries = append(rec.Entries, entries...)

		return rec
	})

	return len(entries), bytes
}

// buildEntry stamps one ingested entry, filling in the batch defaults an
// entry leaves unset.
func buildEntry(logID string, batch *driver.OCILogEntryBatch, item *driver.OCILogEntryItem, ingested time.Time) driver.OCILogEntry {
	id := item.ID
	if id == "" {
		id = idgen.GenerateID("logentry")
	}

	when := item.Time
	if when.IsZero() {
		when = batch.DefaultLogEntryTime
	}

	if when.IsZero() {
		when = ingested
	}

	return driver.OCILogEntry{
		ID:           id,
		LogID:        logID,
		Time:         when.UTC(),
		IngestedTime: ingested,
		Data:         item.Data,
		Source:       batch.Source,
		Subject:      batch.Subject,
		Type:         batch.Type,
	}
}

// Entries returns the entries ingested into a log, ordered as they arrived.
func (m *Mock) Entries(_ context.Context, logID string) ([]driver.OCILogEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rec, ok := m.logs.Get(logID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "log %q not found", logID)
	}

	out := make([]driver.OCILogEntry, len(rec.Entries))
	copy(out, rec.Entries)

	return out, nil
}

// validateBatches rejects a batch missing a field OCI's LogEntryBatch makes
// mandatory, before any batch is ingested, so a rejected call stores nothing.
func validateBatches(batches []driver.OCILogEntryBatch) error {
	for i := range batches {
		b := &batches[i]

		switch {
		case b.Source == "":
			return cerrors.Newf(cerrors.InvalidArgument, "logEntryBatches[%d].source is required", i)
		case b.Type == "":
			return cerrors.Newf(cerrors.InvalidArgument, "logEntryBatches[%d].type is required", i)
		case b.DefaultLogEntryTime.IsZero():
			return cerrors.Newf(cerrors.InvalidArgument, "logEntryBatches[%d].defaultlogentrytime is required", i)
		}
	}

	return nil
}
