package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// RecordChangeAction is what one change of a batch does to its record set.
type RecordChangeAction string

// The record change actions. Cloud DNS changes use only RecordDelete and
// RecordCreate, deletions first.
const (
	RecordCreate RecordChangeAction = "CREATE"
	RecordDelete RecordChangeAction = "DELETE"
	RecordUpsert RecordChangeAction = "UPSERT"
)

// RecordChange is one change of a record change batch. A RecordDelete names
// the record set as it stands now: its name, type, set id, TTL and values.
type RecordChange struct {
	Action RecordChangeAction
	Record RecordConfig
}

// RecordChangeBatcher applies a batch of record changes as one unit.
//
// Route 53 change batches and Cloud DNS changes work this way: the provider
// checks every change against the zone's current record sets and applies all
// of them or none, under its lock, so two batches never interleave.
type RecordChangeBatcher interface {
	// ApplyRecordChanges applies every change of the batch or none of them.
	ApplyRecordChanges(ctx context.Context, zoneID string, changes []RecordChange) error
}

// CNAMEConflictError reports a change that would leave a CNAME record set
// beside a record set of another type at one name. It unwraps to a
// cerrors.FailedPrecondition error; wire handlers use Name to build their
// cloud's own error.
type CNAMEConflictError struct {
	Name string
}

// Error implements the error interface.
func (e *CNAMEConflictError) Error() string {
	return e.Unwrap().Error()
}

// Unwrap returns the FailedPrecondition error this one stands for.
func (e *CNAMEConflictError) Unwrap() error {
	return cerrors.Newf(cerrors.FailedPrecondition,
		"the resource record set at %s would have a CNAME alongside another type", e.Name)
}
