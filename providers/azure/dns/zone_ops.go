package dns

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.AzureZones = (*Mock)(nil)

// apexName is the relative name of a record set at the zone's own name.
const apexName = "@"

// FindZone returns the zone of that name in the scope. The same name can exist
// in several resource groups.
func (m *Mock) FindZone(ctx context.Context, in scope.Scope, name string) (*driver.ZoneInfo, error) {
	zones, err := m.ListZones(ctx, in)
	if err != nil {
		return nil, err
	}

	for i := range zones {
		if strings.EqualFold(zones[i].Name, name) {
			return &zones[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "dns zone %q not found", name)
}

// CreateZoneIfAbsent creates a zone, or refuses with Aborted when the resource
// group already has one of that name.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateZoneIfAbsent(_ context.Context, cfg driver.ZoneConfig) (*driver.ZoneInfo, error) {
	zone, err := m.newZone(&cfg)
	if err != nil {
		return nil, err
	}

	if !m.zones.SetIfAbsent(zone.ID, zone) {
		return nil, cerrors.Newf(cerrors.Aborted, "dns zone %q already exists", cfg.Name)
	}

	return &zone, nil
}

// CheckRecordSetDelete refuses the delete of a record set Azure creates with
// the zone.
//
//cloudemu:nointercept a check inside a delete, which is intercepted itself
func (*Mock) CheckRecordSetDelete(name, recordType string) error {
	return checkApex(name, recordType)
}

// checkApex refuses the delete of a record set Azure creates with the zone.
func checkApex(name, recordType string) error {
	if name != apexName || (recordType != "SOA" && recordType != "NS") {
		return nil
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.AzureReasonApexRecordSet,
		"the record set of type %s at the zone apex cannot be deleted", recordType)
}
