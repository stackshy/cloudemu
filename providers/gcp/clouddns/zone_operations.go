package clouddns

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

func cloneZoneInfo(z *driver.ZoneInfo) *driver.ZoneInfo {
	if z == nil {
		return nil
	}

	out := *z
	out.Tags = make(map[string]string, len(z.Tags))

	for k, v := range z.Tags {
		out.Tags[k] = v
	}

	return &out
}

func opKey(zoneID, id string) string { return zoneID + "/" + id }

// RecordZoneOperation appends an operation to the zone's log. Ids are the
// operation's 1-based position in the zone's log.
func (m *Mock) RecordZoneOperation(_ context.Context, zoneID string, op *driver.ZoneOperation) (*driver.ZoneOperation, error) {
	m.extMu.Lock()
	defer m.extMu.Unlock()

	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	prefix := zoneID + "/"
	count := 0

	for k := range m.zoneOps.All() {
		if strings.HasPrefix(k, prefix) {
			count++
		}
	}

	rec := *op
	rec.ID = strconv.Itoa(count + 1)
	rec.OldZone = cloneZoneInfo(op.OldZone)
	rec.NewZone = cloneZoneInfo(op.NewZone)
	m.zoneOps.Set(opKey(zoneID, rec.ID), rec)

	return &rec, nil
}

// ListZoneOperations returns the zone's operations, oldest first.
func (m *Mock) ListZoneOperations(_ context.Context, zoneID string) ([]driver.ZoneOperation, error) {
	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	prefix := zoneID + "/"
	out := []driver.ZoneOperation{}

	for k, op := range m.zoneOps.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, op)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i].ID)
		b, _ := strconv.Atoi(out[j].ID)

		return a < b
	})

	return out, nil
}

// GetZoneOperation returns one operation of a zone.
func (m *Mock) GetZoneOperation(_ context.Context, zoneID, id string) (*driver.ZoneOperation, error) {
	op, ok := m.zoneOps.Get(opKey(zoneID, id))
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, fmt.Sprintf("The 'parameters.operation' resource named '%s' does not exist.", id))
	}

	return &op, nil
}

// deleteZoneOperations drops a deleted zone's operation log.
func (m *Mock) deleteZoneOperations(zoneID string) {
	prefix := zoneID + "/"

	for k := range m.zoneOps.All() {
		if strings.HasPrefix(k, prefix) {
			m.zoneOps.Delete(k)
		}
	}
}
