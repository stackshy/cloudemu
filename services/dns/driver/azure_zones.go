package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// AzureReasonApexRecordSet is the ARM code that refuses the delete of the SOA or
// NS record set at the apex of a zone.
const AzureReasonApexRecordSet = "BadRequest"

// AzureZones are the calls of Azure DNS that the portable driver does not have.
type AzureZones interface {
	// FindZone returns the zone of that name, in any casing, in the resource
	// group, or NotFound.
	FindZone(ctx context.Context, in scope.Scope, name string) (*ZoneInfo, error)
	// CheckRecordSetDelete refuses the SOA and NS record sets at the apex, which
	// live as long as the zone.
	CheckRecordSetDelete(name, recordType string) error
	// DeleteRecordAtomic deletes a record set whose ETag is ifMatch.
	DeleteRecordAtomic(ctx context.Context, zoneID, name, recordType, ifMatch string) error
}
