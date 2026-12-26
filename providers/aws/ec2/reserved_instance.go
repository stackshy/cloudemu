package ec2

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/cost"
)

// Reserved Instance scope (Scope enum): whether the reservation applies across a
// Region or is pinned to a single Availability Zone.
const (
	scopeRegion = "Region"
	scopeAZ     = "Availability Zone"
)

// Offering classes (OfferingClassType enum).
const (
	offeringClassStandard    = "standard"
	offeringClassConvertible = "convertible"
)

// Offering types (OfferingTypeValues enum): the modern payment-option-named
// offering types.
const (
	offeringTypeAllUpfront     = "All Upfront"
	offeringTypePartialUpfront = "Partial Upfront"
	offeringTypeNoUpfront      = "No Upfront"
)

// Term durations in seconds: a one-year and a three-year commitment.
const (
	riTermOneYear   = int64(365 * 24 * 60 * 60)
	riTermThreeYear = 3 * riTermOneYear
)

// riCurrencyUSD is the only currency the seeded catalog prices in (ISO 4217).
const riCurrencyUSD = "USD"

// riModificationFulfilled is the status of every recorded modification: the
// emulator settles at once, so none stays in "processing".
const riModificationFulfilled = "fulfilled"

// RIProductDescription values the seeded catalog quotes.
const (
	productLinuxUNIX = "Linux/UNIX"
	productWindows   = "Windows"
)

// riTypeM5Large is the instance type of two seeded offerings.
const riTypeM5Large = "m5.large"

// riTenancyDefault is the shared-hardware InstanceTenancy the seeded catalog
// quotes.
const riTenancyDefault = "default"

var (
	_ driver.ReservedInstances = (*Mock)(nil)
	_ cost.Commitments         = (*Mock)(nil)
)

// reservedInstances is a region's purchased Reserved Instances and their
// modification log, saved inside the EC2 snapshot.
type reservedInstances struct {
	// mu makes a purchase, a modification and a snapshot take turns: a
	// modification writes several reservations, its record and its token.
	mu sync.Mutex

	instances     *memstore.Store[*reservedInstance]
	modifications *memstore.Store[*driver.ReservedInstancesModification]
	byModToken    map[string]string // clientToken -> modificationId, for idempotency
}

func newReservedInstances() *reservedInstances {
	return &reservedInstances{
		instances:     memstore.New[*reservedInstance](),
		modifications: memstore.New[*driver.ReservedInstancesModification](),
		byModToken:    map[string]string{},
	}
}

// reservedInstance is one stored reservation.
type reservedInstance struct {
	driver.ReservedInstance
	// Retired marks a reservation that a modification replaced. It is terminal:
	// such a reservation never reports active again, whatever the clock says.
	Retired bool
}

// stateAt derives the reservation's state from now: queued until start, active
// in [start, end), retired at or after end or once modified.
func (ri *reservedInstance) stateAt(now time.Time) string {
	switch {
	case ri.Retired, !now.Before(ri.End):
		return driver.ReservedInstanceStateRetired
	case now.Before(ri.Start):
		return driver.ReservedInstanceStateQueued
	default:
		return driver.ReservedInstanceStateActive
	}
}

// seedRIOfferings returns a representative Reserved Instance offering catalog
// spanning the standard/convertible offering classes, both term lengths, all
// three payment (offering) types, Region and AZ scopes, and the Linux/UNIX and
// Windows product descriptions. The catalog is static, so it is not saved.
func seedRIOfferings(region string) []driver.ReservedInstancesOffering {
	az := region + "a"

	return []driver.ReservedInstancesOffering{
		{
			ID: "649fd0c8-1yr-std-noupfront", InstanceType: "t3.medium", Scope: scopeRegion,
			Duration: riTermOneYear, RecurringHourly: 0.0308,
			CurrencyCode: riCurrencyUSD, ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeNoUpfront,
			PricingTiers: []driver.ReservedInstancesPricingTier{{Count: 10, Price: 0}},
		},
		{
			ID: "438012d3-3yr-std-allupfront", InstanceType: riTypeM5Large, Scope: scopeRegion,
			Duration: riTermThreeYear, FixedPrice: 1200,
			CurrencyCode: riCurrencyUSD, ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeAllUpfront,
			PricingTiers: []driver.ReservedInstancesPricingTier{{Count: 10, Price: 1200}, {Count: 40, Price: 1150}},
		},
		{
			ID: "7c3e91a0-1yr-conv-partial", InstanceType: riTypeM5Large, AvailabilityZone: az, Scope: scopeAZ,
			Duration: riTermOneYear, FixedPrice: 480, RecurringHourly: 0.028,
			CurrencyCode: riCurrencyUSD, ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassConvertible, OfferingType: offeringTypePartialUpfront,
			PricingTiers: []driver.ReservedInstancesPricingTier{{Count: 10, Price: 480}},
		},
		{
			ID: "b19a44f5-1yr-std-noupfront-win", InstanceType: "c5.xlarge", Scope: scopeRegion,
			Duration: riTermOneYear, UsagePrice: 0.10, RecurringHourly: 0.121,
			CurrencyCode: riCurrencyUSD, ProductDescription: productWindows, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeNoUpfront,
			PricingTiers: []driver.ReservedInstancesPricingTier{{Count: 10, Price: 0}},
		},
	}
}

// DescribeReservedInstancesOfferings returns the seeded offering catalog of
// the region.
func (m *Mock) DescribeReservedInstancesOfferings(_ context.Context) ([]driver.ReservedInstancesOffering, error) {
	return seedRIOfferings(m.opts.Region), nil
}

// PurchaseReservedInstancesOffering buys a reservation against a seeded
// offering. A future PurchaseTime queues it until that time; otherwise it is
// active at once. A LimitPrice below the offering's total fixed price is
// rejected (marketplace price protection), matching the real API.
func (m *Mock) PurchaseReservedInstancesOffering(
	_ context.Context, in driver.PurchaseReservedInstancesOfferingInput,
) (string, error) {
	offerings := seedRIOfferings(m.opts.Region)

	i := slices.IndexFunc(offerings, func(o driver.ReservedInstancesOffering) bool { return o.ID == in.OfferingID })
	if i < 0 {
		return "", cerrors.Newf(cerrors.InvalidArgument, "reserved instances offering not found: %s", in.OfferingID)
	}

	off := &offerings[i]
	count := max(in.InstanceCount, 1)

	if in.LimitPrice != nil && off.FixedPrice*float64(count) > *in.LimitPrice {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"total price exceeds LimitPrice %.2f", *in.LimitPrice)
	}

	start := m.opts.Clock.Now().UTC()
	if in.PurchaseTime.After(start) {
		start = in.PurchaseTime.UTC()
	}

	ri := &reservedInstance{ReservedInstance: driver.ReservedInstance{
		ID:                 idgen.UUID(),
		OfferingID:         off.ID,
		InstanceType:       off.InstanceType,
		AvailabilityZone:   off.AvailabilityZone,
		Scope:              off.Scope,
		Duration:           off.Duration,
		Start:              start,
		End:                start.Add(time.Duration(off.Duration) * time.Second),
		FixedPrice:         off.FixedPrice,
		UsagePrice:         off.UsagePrice,
		RecurringHourly:    off.RecurringHourly,
		InstanceCount:      count,
		ProductDescription: off.ProductDescription,
		InstanceTenancy:    off.InstanceTenancy,
		OfferingClass:      off.OfferingClass,
		OfferingType:       off.OfferingType,
		CurrencyCode:       off.CurrencyCode,
	}}

	s := m.reservedInstances

	s.mu.Lock()
	defer s.mu.Unlock()

	s.instances.Set(ri.ID, ri)

	return ri.ID, nil
}

// DescribeReservedInstances returns a copy of every reservation, in ascending
// id order, with its state at the clock's current time.
func (m *Mock) DescribeReservedInstances(_ context.Context) ([]driver.ReservedInstance, error) {
	now := m.opts.Clock.Now().UTC()
	all := m.reservedInstances.instances.SortedValues()
	out := make([]driver.ReservedInstance, 0, len(all))

	for _, ri := range all {
		c := ri.Clone().ReservedInstance
		c.State = ri.stateAt(now)
		out = append(out, c)
	}

	return out, nil
}

// ModifyReservedInstances records a modification and settles it at once: each
// target configuration mints a new active reservation (the source's terms with
// the target's overrides) and the source reservations are retired for good. The
// net hourly commitment is preserved: the new reservations replace the retired
// sources in the Commitments feed. A repeated ClientToken is idempotent.
func (m *Mock) ModifyReservedInstances(_ context.Context, in driver.ModifyReservedInstancesInput) (string, error) {
	if len(in.ReservedInstancesIDs) == 0 || len(in.Targets) == 0 {
		return "", cerrors.New(cerrors.InvalidArgument,
			"ModifyReservedInstances requires reserved instance ids and target configurations")
	}

	now := m.opts.Clock.Now().UTC()
	s := m.reservedInstances

	s.mu.Lock()
	defer s.mu.Unlock()

	if in.ClientToken != "" {
		if id, seen := s.byModToken[in.ClientToken]; seen {
			return id, nil
		}
	}

	var tmpl *reservedInstance // the first source

	for _, id := range in.ReservedInstancesIDs {
		ri, ok := s.instances.Get(id)
		if !ok {
			return "", cerrors.Newf(cerrors.NotFound, "reserved instance not found: %s", id)
		}

		if state := ri.stateAt(now); state != driver.ReservedInstanceStateActive {
			return "", cerrors.Newf(cerrors.FailedPrecondition,
				"reserved instance %s is %s, only active reservations can be modified", id, state)
		}

		if tmpl == nil {
			tmpl = ri
		}
	}

	return s.applyModification(&in, tmpl, now), nil
}

// applyModification mints the target reservations from tmpl, retires the
// sources and records the modification. The caller holds s.mu.
func (s *reservedInstances) applyModification(
	in *driver.ModifyReservedInstancesInput, tmpl *reservedInstance, now time.Time,
) string {
	results := make([]driver.ReservedInstancesModificationResult, 0, len(in.Targets))

	for _, target := range in.Targets {
		newRI := reservationFromTarget(tmpl, target, now)
		s.instances.Set(newRI.ID, newRI)

		results = append(results, driver.ReservedInstancesModificationResult{
			ReservedInstancesID: newRI.ID,
			AvailabilityZone:    newRI.AvailabilityZone,
			InstanceCount:       newRI.InstanceCount,
			InstanceType:        newRI.InstanceType,
			Platform:            newRI.ProductDescription,
			Scope:               newRI.Scope,
		})
	}

	for _, id := range in.ReservedInstancesIDs {
		s.instances.Update(id, func(ri *reservedInstance) *reservedInstance {
			ri.Retired = true

			return ri
		})
	}

	modID := idgen.UUID()
	s.modifications.Set(modID, &driver.ReservedInstancesModification{
		ID:            modID,
		ClientToken:   in.ClientToken,
		Status:        riModificationFulfilled,
		CreateDate:    now,
		UpdateDate:    now,
		EffectiveDate: now,
		SourceIDs:     slices.Clone(in.ReservedInstancesIDs),
		Results:       results,
	})

	if in.ClientToken != "" {
		s.byModToken[in.ClientToken] = modID
	}

	return modID
}

// reservationFromTarget mints a new active reservation from a source template
// with a target configuration's overrides applied. The new reservation keeps the
// source's remaining term (same end), so the modification neither extends nor
// shortens the commitment.
func reservationFromTarget(
	tmpl *reservedInstance, target driver.ReservedInstancesConfiguration, now time.Time,
) *reservedInstance {
	newRI := *tmpl
	newRI.ID = idgen.UUID()
	newRI.Start = now
	newRI.Tags = nil

	if target.AvailabilityZone != "" {
		newRI.AvailabilityZone = target.AvailabilityZone
	}

	if target.InstanceCount > 0 {
		newRI.InstanceCount = target.InstanceCount
	}

	if target.InstanceType != "" {
		newRI.InstanceType = target.InstanceType
	}

	if target.Platform != "" {
		newRI.ProductDescription = target.Platform
	}

	if target.Scope != "" {
		newRI.Scope = target.Scope
	}

	return &newRI
}

// DescribeReservedInstancesModifications returns copies of the recorded
// modifications matching the id and client-token lists, in ascending id order.
func (m *Mock) DescribeReservedInstancesModifications(
	_ context.Context, ids, clientTokens []string,
) ([]driver.ReservedInstancesModification, error) {
	all := m.reservedInstances.modifications.SortedValues()
	out := make([]driver.ReservedInstancesModification, 0, len(all))

	for _, mod := range all {
		if len(ids) > 0 && !slices.Contains(ids, mod.ID) {
			continue
		}

		if len(clientTokens) > 0 && !slices.Contains(clientTokens, mod.ClientToken) {
			continue
		}

		out = append(out, *mod.Clone())
	}

	return out, nil
}

// ListActive satisfies cost.Commitments: it returns every Reserved Instance
// that is active at the given time, in the provider-agnostic cost.Commitment
// shape the billing engine amortizes. The hourly commitment is the
// reservation's recurring hourly charge times its instance count. State is
// resolved from at, so a reservation bought with a future PurchaseTime starts
// feeding commitments at its start and drops out at its end.
func (m *Mock) ListActive(_ context.Context, at time.Time) ([]cost.Commitment, error) {
	var out []cost.Commitment

	for _, ri := range m.reservedInstances.instances.SortedValues() {
		if ri.stateAt(at) != driver.ReservedInstanceStateActive {
			continue
		}

		out = append(out, cost.Commitment{
			ID:                  ri.ID,
			Provider:            "aws",
			Kind:                cost.KindReservedInstance,
			Scope:               m.opts.Region,
			HourlyCommitmentUSD: ri.RecurringHourly * float64(ri.InstanceCount),
			Start:               ri.Start,
			End:                 ri.End,
		})
	}

	return out, nil
}

type riSnapshot struct {
	Instances     json.RawMessage   `json:"instances,omitempty"`
	Modifications json.RawMessage   `json:"modifications,omitempty"`
	ByModToken    map[string]string `json:"byModToken,omitempty"`
}

// encodeState captures the purchased reservations, the modification log and
// the client-token index.
func (s *reservedInstances) encodeState() (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	instances, err := s.instances.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("reserved instances: snapshot: %w", err)
	}

	mods, err := s.modifications.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("reserved instances: snapshot modifications: %w", err)
	}

	return json.Marshal(riSnapshot{Instances: instances, Modifications: mods, ByModToken: s.byModToken})
}

// loadState replaces the reservations, modifications and client-token index
// with what encodeState captured.
func (s *reservedInstances) loadState(raw json.RawMessage) error {
	var snap riSnapshot
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &snap); err != nil {
			return fmt.Errorf("reserved instances: restore: %w", err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.instances.Clear()
	s.modifications.Clear()

	if len(snap.Instances) > 0 {
		if err := s.instances.LoadSnapshot(snap.Instances); err != nil {
			return fmt.Errorf("reserved instances: restore: %w", err)
		}
	}

	if len(snap.Modifications) > 0 {
		if err := s.modifications.LoadSnapshot(snap.Modifications); err != nil {
			return fmt.Errorf("reserved instances: restore modifications: %w", err)
		}
	}

	s.byModToken = maps.Clone(snap.ByModToken)
	if s.byModToken == nil {
		s.byModToken = map[string]string{}
	}

	return nil
}
