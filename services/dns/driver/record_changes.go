package driver

import (
	"context"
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
	// TTLSet reports that the change states a TTL, which tells a TTL of 0 from
	// none.
	TTLSet bool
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

// ReasonCNAMEConflict is a FailedPrecondition for a change that would leave a
// CNAME record set beside a record set of another type at one name.
const ReasonCNAMEConflict = "CNAMEConflict"

// Reasons of the other changes Cloud DNS refuses with a FailedPrecondition.
// https://cloud.google.com/dns/docs/reference/json/v1/changes
const (
	// ReasonZoneNotEmpty is a delete of a zone that still holds record sets.
	ReasonZoneNotEmpty = "containerNotEmpty"
	// ReasonDeletionMismatch is a deletion that is not the stored record set.
	ReasonDeletionMismatch = "conditionNotMet"
)
