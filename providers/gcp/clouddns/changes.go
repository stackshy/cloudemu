package clouddns

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

// AppendChange appends a change to the zone's log. Its id is its index in the
// log, starting at "0".
func (m *Mock) AppendChange(_ context.Context, zoneID string, change *driver.GCPChange) (*driver.GCPChange, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	log, _ := m.changes.Get(zoneID)

	rec := *change
	rec.ID = strconv.Itoa(len(log))
	rec.Additions = cloneRecords(change.Additions)
	rec.Deletions = cloneRecords(change.Deletions)

	// Copy before appending so a slice handed out by ListChanges is never written.
	m.changes.Set(zoneID, append(log[:len(log):len(log)], rec))

	return &rec, nil
}

// ListChanges returns the zone's changes, oldest first.
func (m *Mock) ListChanges(_ context.Context, zoneID string) ([]driver.GCPChange, error) {
	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	log, _ := m.changes.Get(zoneID)
	out := make([]driver.GCPChange, len(log))

	for i := range log {
		out[i] = log[i]
		out[i].Additions = cloneRecords(log[i].Additions)
		out[i].Deletions = cloneRecords(log[i].Deletions)
	}

	return out, nil
}

func cloneRecords(in []driver.RecordInfo) []driver.RecordInfo {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.RecordInfo, len(in))

	for i := range in {
		out[i] = in[i]
		out[i].Values = append([]string(nil), in[i].Values...)
		out[i].RoutingPolicy = cloneRouting(in[i].RoutingPolicy)
	}

	return out
}
