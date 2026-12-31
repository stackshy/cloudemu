package clouddns

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// operationService is the Service of the operations Cloud DNS records.
const operationService = "clouddns"

// zoneOperationDetail is what the record of a managed zone operation keeps
// beside the zone after the change, which is its result.
type zoneOperationDetail struct {
	User    string
	OldZone *driver.ZoneInfo
}

func zoneOperationParent(zoneID string) string { return "managedZones/" + zoneID }

func zoneOperationName(zoneID, id string) string {
	return zoneOperationParent(zoneID) + "/operations/" + id
}

// RecordZoneOperation appends an operation to the zone's log and stamps its
// start time. Its id is one past the zone's newest operation, the first is "1".
func (m *Mock) RecordZoneOperation(ctx context.Context, zoneID string, op *driver.ZoneOperation) (*driver.ZoneOperation, error) {
	// The next id and the record are one step for this zone.
	release := m.zoneLogs.HoldKeys(ctx, zoneID)
	defer release()

	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	detail, err := json.Marshal(zoneOperationDetail{User: op.User, OldZone: op.OldZone})
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "managed zone %q operation: %v", zoneID, err)
	}

	id, err := m.nextZoneOperationID(ctx, zoneID)
	if err != nil {
		return nil, err
	}

	rec, err := operations.RecordResult(m.ops, opdriver.Start{
		Name:     zoneOperationName(zoneID, id),
		Kind:     opdriver.KindLRO,
		Service:  operationService,
		Parent:   zoneOperationParent(zoneID),
		Type:     op.Type,
		Target:   zoneID,
		TargetID: id,
		Detail:   detail,
	}, op.NewZone)
	if err != nil {
		return nil, err
	}

	return toZoneOperation(&rec)
}

// nextZoneOperationID returns the id of the zone's next operation. The caller
// holds the zone's key.
func (m *Mock) nextZoneOperationID(ctx context.Context, zoneID string) (string, error) {
	recs, err := m.zoneOperations(ctx, zoneID)
	if err != nil || len(recs) == 0 {
		return "1", err
	}

	last := recs[len(recs)-1]

	n, err := strconv.Atoi(last.TargetID)
	if err != nil {
		return "", cerrors.Newf(cerrors.Internal, "operation %s: %v", last.Name, err)
	}

	return strconv.Itoa(n + 1), nil
}

// zoneOperations returns the zone's records, oldest first.
func (m *Mock) zoneOperations(ctx context.Context, zoneID string) ([]opdriver.Operation, error) {
	return m.ops.ListOperations(ctx, zoneOperationParent(zoneID), opdriver.Filter{Service: operationService})
}

// toZoneOperation is a record in the driver's shape.
func toZoneOperation(rec *opdriver.Operation) (*driver.ZoneOperation, error) {
	var detail zoneOperationDetail
	if err := json.Unmarshal(rec.Detail, &detail); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: %v", rec.Name, err)
	}

	out := driver.ZoneOperation{
		ID: rec.TargetID, Type: rec.Type, User: detail.User, StartTime: rec.Started.Format(time.RFC3339), OldZone: detail.OldZone,
	}

	if rec.Result != nil {
		if err := json.Unmarshal(rec.Result, &out.NewZone); err != nil {
			return nil, cerrors.Newf(cerrors.Internal, "operation %s: %v", rec.Name, err)
		}
	}

	return &out, nil
}

// ListZoneOperations returns the zone's operations, oldest first.
func (m *Mock) ListZoneOperations(ctx context.Context, zoneID string) ([]driver.ZoneOperation, error) {
	if !m.zones.Has(zoneID) {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	recs, err := m.zoneOperations(ctx, zoneID)
	if err != nil {
		return nil, err
	}

	out := make([]driver.ZoneOperation, 0, len(recs))

	for i := range recs {
		op, err := toZoneOperation(&recs[i])
		if err != nil {
			return nil, err
		}

		out = append(out, *op)
	}

	return out, nil
}

// GetZoneOperation returns one operation of a zone.
func (m *Mock) GetZoneOperation(ctx context.Context, zoneID, id string) (*driver.ZoneOperation, error) {
	rec, err := operations.Owned(ctx, m.ops, operationService, zoneOperationName(zoneID, id))
	if cerrors.IsNotFound(err) {
		return nil, cerrors.Newf(cerrors.NotFound, "The 'parameters.operation' resource named '%s' does not exist.", id)
	}

	if err != nil {
		return nil, err
	}

	return toZoneOperation(rec)
}

// deleteZoneOperations drops a deleted zone's operation log.
func (m *Mock) deleteZoneOperations(ctx context.Context, zoneID string) error {
	return operations.DeleteUnder(ctx, m.ops, operationService, zoneOperationParent(zoneID))
}
