package ec2

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/cost"
)

// Reserved Instance lifecycle states (a subset of the ReservedInstanceState
// enum). State is never frozen at purchase time. It is derived from the clock
// on every read (EffectiveState): queued before start, active in [start, end),
// retired at or after end. A source RI retired by a modification is terminally
// retired and short-circuits the time rule.
const (
	riStateActive  = "active"
	riStateQueued  = "queued"
	riStateRetired = "retired"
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

// RICurrencyUSD is the only currency the seeded catalog prices in (ISO 4217).
const RICurrencyUSD = "USD"

// Default RIProductDescription values the seeded catalog quotes.
const (
	productLinuxUNIX = "Linux/UNIX"
	productWindows   = "Windows"
)

// riTypeM5Large is the instance type of two seeded offerings.
const riTypeM5Large = "m5.large"

// riTenancyDefault is the shared-hardware InstanceTenancy the seeded catalog
// quotes.
const riTenancyDefault = "default"

// ReservedInstance is one purchased Reserved Instance. It is a billing
// instrument, not a compute resource, so it lives beside the EC2 mock rather
// than in it.
type ReservedInstance struct {
	ID                 string
	OfferingID         string
	InstanceType       string
	AvailabilityZone   string
	Scope              string
	Duration           int64
	Start              time.Time
	End                time.Time
	FixedPrice         float64
	UsagePrice         float64
	RecurringHourly    float64
	InstanceCount      int32
	ProductDescription string
	InstanceTenancy    string
	OfferingClass      string
	OfferingType       string
	CurrencyCode       string
	Tags               map[string]string
	// retired marks a source RI that a ModifyReservedInstances request replaced.
	// It is terminal and sticky, short-circuiting the clock-derived state so a
	// modified reservation never reports active again.
	Retired bool
}

// EffectiveState resolves an RI's current state from now rather than a value
// frozen at purchase: queued until start, active in [start, end), retired at or
// after end. A reservation retired by a modification stays retired regardless of
// the clock.
func (ri *ReservedInstance) EffectiveState(now time.Time) string {
	if ri.Retired {
		return riStateRetired
	}

	switch {
	case now.Before(ri.Start):
		return riStateQueued
	case now.Before(ri.End):
		return riStateActive
	default:
		return riStateRetired
	}
}

// RIOffering is one entry in the seeded DescribeReservedInstancesOfferings
// catalog. A PurchaseReservedInstancesOffering request names an offering by id;
// the purchased reservation inherits the offering's terms.
type RIOffering struct {
	ID                 string
	InstanceType       string
	AvailabilityZone   string
	Scope              string
	Duration           int64
	FixedPrice         float64
	UsagePrice         float64
	RecurringHourly    float64
	ProductDescription string
	InstanceTenancy    string
	OfferingClass      string
	OfferingType       string
	Marketplace        bool
	// pricingTiers are the volume-discount PricingDetail rows (count, price).
	PricingTiers []RIPricingTier
}

// RIPricingTier is one PricingDetail row: the number of reservations available at
// the given per-instance price.
type RIPricingTier struct {
	Count int32
	Price float64
}

// RIModification is one recorded ModifyReservedInstances request. The emulator
// settles instantly, so a recorded modification lands "fulfilled" immediately and
// no request lingers in "processing".
type RIModification struct {
	ID            string
	ClientToken   string
	Status        string
	CreateDate    time.Time
	UpdateDate    time.Time
	EffectiveDate time.Time
	SourceIDs     []string
	Results       []RIModificationResult
}

// RIModificationResult links a target configuration to the RI created to satisfy
// it. reservedInstancesID is populated because the emulator fulfills instantly.
type RIModificationResult struct {
	ReservedInstancesID string
	AvailabilityZone    string
	InstanceCount       int32
	InstanceType        string
	Platform            string
	Scope               string
}

// ReservedInstances is a region's Reserved Instance state: the purchased set,
// the modification log and the client-token index, all saved by Snapshot. The
// offering catalog is static, seeded at construction.
type ReservedInstances struct {
	mu     sync.Mutex
	clock  config.Clock
	region string

	instances     *memstore.Store[*ReservedInstance]
	modifications *memstore.Store[*RIModification]
	offerings     []RIOffering
	byModToken    map[string]string // clientToken -> modificationId, for idempotency
}

// ReservedInstances returns the region's Reserved Instance state.
func (m *Mock) ReservedInstances() *ReservedInstances { return m.reservedInstances }

// NewReservedInstances returns the Reserved Instance state of opts' region
// with the offering catalog seeded.
func NewReservedInstances(opts *config.Options) *ReservedInstances {
	return &ReservedInstances{
		clock:         opts.Clock,
		region:        opts.Region,
		instances:     memstore.New[*ReservedInstance](),
		modifications: memstore.New[*RIModification](),
		offerings:     seedRIOfferings(opts.Region),
		byModToken:    map[string]string{},
	}
}

// seedRIOfferings returns a representative Reserved Instance offering catalog
// spanning the standard/convertible offering classes, both term lengths, all
// three payment (offering) types, Region and AZ scopes, and the Linux/UNIX and
// Windows product descriptions.
func seedRIOfferings(region string) []RIOffering {
	az := region + "a"

	return []RIOffering{
		{
			ID: "649fd0c8-1yr-std-noupfront", InstanceType: "t3.medium", Scope: scopeRegion,
			Duration: riTermOneYear, RecurringHourly: 0.0308,
			ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeNoUpfront,
			PricingTiers: []RIPricingTier{{Count: 10, Price: 0}},
		},
		{
			ID: "438012d3-3yr-std-allupfront", InstanceType: riTypeM5Large, Scope: scopeRegion,
			Duration: riTermThreeYear, FixedPrice: 1200,
			ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeAllUpfront,
			PricingTiers: []RIPricingTier{{Count: 10, Price: 1200}, {Count: 40, Price: 1150}},
		},
		{
			ID: "7c3e91a0-1yr-conv-partial", InstanceType: riTypeM5Large, AvailabilityZone: az, Scope: scopeAZ,
			Duration: riTermOneYear, FixedPrice: 480, RecurringHourly: 0.028,
			ProductDescription: productLinuxUNIX, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassConvertible, OfferingType: offeringTypePartialUpfront,
			PricingTiers: []RIPricingTier{{Count: 10, Price: 480}},
		},
		{
			ID: "b19a44f5-1yr-std-noupfront-win", InstanceType: "c5.xlarge", Scope: scopeRegion,
			Duration: riTermOneYear, UsagePrice: 0.10, RecurringHourly: 0.121,
			ProductDescription: productWindows, InstanceTenancy: riTenancyDefault,
			OfferingClass: offeringClassStandard, OfferingType: offeringTypeNoUpfront,
			PricingTiers: []RIPricingTier{{Count: 10, Price: 0}},
		},
	}
}

// findOffering returns the seeded offering with the given id.
func (s *ReservedInstances) findOffering(id string) (*RIOffering, bool) {
	for i := range s.offerings {
		if s.offerings[i].ID == id {
			return &s.offerings[i], true
		}
	}

	return nil, false
}

// RIPurchaseInput is the decoded PurchaseReservedInstancesOffering request.
type RIPurchaseInput struct {
	OfferingID    string
	InstanceCount int32
	LimitPrice    *float64
	PurchaseTime  time.Time
}

// Offerings returns a copy of the seeded catalog.
func (s *ReservedInstances) Offerings() []RIOffering {
	out := make([]RIOffering, len(s.offerings))
	for i := range s.offerings {
		out[i] = s.offerings[i]
		out[i].PricingTiers = slices.Clone(s.offerings[i].PricingTiers)
	}

	return out
}

// Purchase buys a Reserved Instance against a seeded offering. A future
// purchaseTime queues the reservation (state queued, effective from that time);
// otherwise it is immediately active. A LimitPrice below the offering's total
// fixed price is rejected (marketplace price protection), matching the real API.
func (s *ReservedInstances) Purchase(in *RIPurchaseInput) (string, error) {
	off, ok := s.findOffering(in.OfferingID)
	if !ok {
		return "", cerrors.Newf(cerrors.InvalidArgument, "reserved instances offering not found: %s", in.OfferingID)
	}

	count := in.InstanceCount
	if count < 1 {
		count = 1
	}

	if in.LimitPrice != nil && off.FixedPrice*float64(count) > *in.LimitPrice {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"total price exceeds LimitPrice %.2f", *in.LimitPrice)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now().UTC()
	start := now

	if in.PurchaseTime.After(now) {
		start = in.PurchaseTime.UTC()
	}

	id := idgen.UUID()
	s.instances.Set(id, &ReservedInstance{
		ID:                 id,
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
		CurrencyCode:       RICurrencyUSD,
	})

	return id, nil
}

// List returns a copy of every reservation, in ascending id order, and the
// clock time to resolve their effective state at, so a describe reflects
// lifecycle transitions without changing stored state.
func (s *ReservedInstances) List() (list []*ReservedInstance, now time.Time) {
	all := s.instances.All()
	out := make([]*ReservedInstance, 0, len(all))

	for _, ri := range all {
		out = append(out, ri.clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, s.clock.Now().UTC()
}

// RIModifyInput is the decoded ModifyReservedInstances request.
type RIModifyInput struct {
	ClientToken   string
	ReservedIDs   []string
	TargetConfigs []RITargetConfig
}

// RITargetConfig is one requested ReservedInstancesConfiguration target.
type RITargetConfig struct {
	AvailabilityZone string
	InstanceCount    int32
	InstanceType     string
	Platform         string
	Scope            string
}

// Modify records a ModifyReservedInstances request and settles it instantly:
// each target configuration mints a new active reservation (inheriting the
// source terms, with the AZ/count/type/platform/scope overrides applied) and the
// source reservations are terminally retired. The net hourly commitment is
// preserved: the new reservations replace the retired sources in the
// Commitments feed. A repeated clientToken is idempotent.
func (s *ReservedInstances) Modify(in *RIModifyInput) (string, error) {
	if len(in.ReservedIDs) == 0 || len(in.TargetConfigs) == 0 {
		return "", cerrors.New(cerrors.InvalidArgument,
			"ModifyReservedInstances requires reserved instance ids and target configurations")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if in.ClientToken != "" {
		if id, seen := s.byModToken[in.ClientToken]; seen {
			return id, nil
		}
	}

	now := s.clock.Now().UTC()
	sources := make([]*ReservedInstance, 0, len(in.ReservedIDs))

	for _, id := range in.ReservedIDs {
		ri, ok := s.instances.Get(id)
		if !ok {
			return "", cerrors.Newf(cerrors.NotFound, "reserved instance not found: %s", id)
		}

		if state := ri.EffectiveState(now); state != riStateActive {
			return "", cerrors.Newf(cerrors.FailedPrecondition,
				"reserved instance %s is %s, only active reservations can be modified", id, state)
		}

		sources = append(sources, ri)
	}

	return s.applyModification(in, sources, now), nil
}

// applyModification mints the target reservations, retires the sources and
// records the (instantly fulfilled) modification. The caller holds s.mu.
func (s *ReservedInstances) applyModification(in *RIModifyInput, sources []*ReservedInstance, now time.Time) string {
	tmpl := sources[0]
	results := make([]RIModificationResult, 0, len(in.TargetConfigs))

	for _, tc := range in.TargetConfigs {
		newRI := reservationFromTarget(tmpl, tc, now)
		s.instances.Set(newRI.ID, newRI)

		results = append(results, RIModificationResult{
			ReservedInstancesID: newRI.ID,
			AvailabilityZone:    newRI.AvailabilityZone,
			InstanceCount:       newRI.InstanceCount,
			InstanceType:        newRI.InstanceType,
			Platform:            newRI.ProductDescription,
			Scope:               newRI.Scope,
		})
	}

	sourceIDs := make([]string, len(sources))

	for i, src := range sources {
		retired := src.clone()
		retired.Retired = true
		s.instances.Set(src.ID, retired)
		sourceIDs[i] = src.ID
	}

	modID := idgen.UUID()
	s.modifications.Set(modID, &RIModification{
		ID:            modID,
		ClientToken:   in.ClientToken,
		Status:        "fulfilled",
		CreateDate:    now,
		UpdateDate:    now,
		EffectiveDate: now,
		SourceIDs:     sourceIDs,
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
func reservationFromTarget(tmpl *ReservedInstance, tc RITargetConfig, now time.Time) *ReservedInstance {
	newRI := *tmpl
	newRI.ID = idgen.UUID()
	newRI.Retired = false
	newRI.Start = now
	newRI.Tags = nil

	if tc.AvailabilityZone != "" {
		newRI.AvailabilityZone = tc.AvailabilityZone
	}

	if tc.InstanceCount > 0 {
		newRI.InstanceCount = tc.InstanceCount
	}

	if tc.InstanceType != "" {
		newRI.InstanceType = tc.InstanceType
	}

	if tc.Platform != "" {
		newRI.ProductDescription = tc.Platform
	}

	if tc.Scope != "" {
		newRI.Scope = tc.Scope
	}

	return &newRI
}

// Modifications returns copies of the recorded modifications matching the id and
// client-token filters, in ascending id order.
func (s *ReservedInstances) Modifications(ids, clientTokens []string) []*RIModification {
	idSet := toStringSet(ids)
	tokenSet := toStringSet(clientTokens)

	all := s.modifications.All()
	out := make([]*RIModification, 0, len(all))

	for _, m := range all {
		if len(idSet) > 0 {
			if _, ok := idSet[m.ID]; !ok {
				continue
			}
		}

		if len(tokenSet) > 0 {
			if _, ok := tokenSet[m.ClientToken]; !ok {
				continue
			}
		}

		c := *m
		c.SourceIDs = slices.Clone(m.SourceIDs)
		c.Results = slices.Clone(m.Results)
		out = append(out, &c)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// ListActive satisfies cost.Commitments: it returns every Reserved Instance
// whose clock-derived effective state at instant at is active, normalized to the
// provider-agnostic cost.Commitment shape the billing engine amortizes. The
// hourly commitment is the reservation's recurring hourly charge times its
// instance count, i.e. the effective dollar commitment per hour. State is resolved
// from at (not purchase), so an RI bought with a future purchaseTime starts
// feeding commitments once at reaches its start, and an expired reservation
// drops out at its end. A later Cost Explorer coverage/utilization handler
// (billing-parity step 3) reads real purchased commitments through this,
// alongside the Savings Plans source (union them via cost.Combine).
func (s *ReservedInstances) ListActive(_ context.Context, at time.Time) ([]cost.Commitment, error) {
	var out []cost.Commitment

	for _, ri := range s.instances.All() {
		if ri.EffectiveState(at) != riStateActive {
			continue
		}

		out = append(out, cost.Commitment{
			ID:                  ri.ID,
			Provider:            "aws",
			Kind:                cost.KindReservedInstance,
			Scope:               s.region,
			HourlyCommitmentUSD: ri.RecurringHourly * float64(ri.InstanceCount),
			Start:               ri.Start,
			End:                 ri.End,
		})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

func (ri *ReservedInstance) clone() *ReservedInstance {
	out := *ri
	out.Tags = maps.Clone(ri.Tags)

	return &out
}

func toStringSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}

	out := make(map[string]struct{}, len(items))
	for _, i := range items {
		out[i] = struct{}{}
	}

	return out
}

var _ snapshot.Snapshottable = (*ReservedInstances)(nil)

type riSnapshot struct {
	Instances     json.RawMessage   `json:"instances,omitempty"`
	Modifications json.RawMessage   `json:"modifications,omitempty"`
	ByModToken    map[string]string `json:"byModToken,omitempty"`
}

// Snapshot captures the purchased reservations, the modification log and the
// client-token index. The offering catalog is static and rebuilt at
// construction. includeAssets is unused.
func (s *ReservedInstances) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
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

// Restore replaces the reservations, modifications and client-token index
// with a snapshot.
func (s *ReservedInstances) Restore(_ context.Context, raw json.RawMessage) error {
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
