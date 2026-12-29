package emr

import (
	"context"
	"math"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

const (
	// maxFleetTypes is how many instance types a fleet may list, and
	// maxFleetTypesAllocation the limit once it sets an allocation strategy.
	maxFleetTypes           = 5
	maxFleetTypesAllocation = 30

	// maxFleetInstances is the most nodes one fleet may be provisioned with.
	maxFleetInstances = 4000

	// fullOnDemandPrice is the default Spot bid, in percent of the On-Demand price.
	fullOnDemandPrice = 100
)

// buildFleet creates one instance fleet provisioned to its target capacities.
func (s *Mock) buildFleet(c *driver.Cluster, cfg *driver.InstanceFleetConfig, now time.Time) *driver.InstanceFleet {
	f := &driver.InstanceFleet{
		ID:                     s.newID("if-"),
		Name:                   deref(cfg.Name),
		FleetType:              cfg.InstanceFleetType,
		Context:                deref(cfg.Context),
		TargetOnDemandCapacity: derefInt32(cfg.TargetOnDemandCapacity),
		TargetSpotCapacity:     derefInt32(cfg.TargetSpotCapacity),
		InstanceTypeConfigs:    storedTypeConfigs(cfg.InstanceTypeConfigs),
		LaunchSpecifications:   clonePtr(cfg.LaunchSpecifications),
		ResizeSpecifications:   clonePtr(cfg.ResizeSpecifications),
		State:                  nodeStateOf(c.State),
		Created:                now,
	}

	if f.State == nodeRunning {
		f.Ready = &now
	}

	s.fillFleet(c, f, now)

	return f
}

// storedTypeConfigs copies a fleet's instance types with the documented
// defaults filled in: weight 1 and a bid of the full On-Demand price.
func storedTypeConfigs(in []driver.InstanceTypeConfig) []driver.InstanceTypeConfig {
	out := cloneSlice(in)

	for i := range out {
		if out[i].WeightedCapacity == nil {
			out[i].WeightedCapacity = int32Ptr(1)
		}

		if out[i].BidPrice == nil && out[i].BidPriceAsPercentageOfOnDemandPrice == nil {
			bid := float64(fullOnDemandPrice)
			out[i].BidPriceAsPercentageOfOnDemandPrice = &bid
		}
	}

	return out
}

// fillFleet adds or removes nodes until each market meets its target. The last
// node may overshoot the target by part of its weight, as it does on EMR. There
// is no capacity market here, so every node is of the fleet's preferred type.
func (s *Mock) fillFleet(c *driver.Cluster, f *driver.InstanceFleet, now time.Time) {
	others := len(allInstances(c))
	if findFleet(c, f.ID) != nil {
		others -= len(f.Instances)
	}

	for _, m := range []struct {
		market string
		target int32
	}{{marketOnDemand, f.TargetOnDemandCapacity}, {marketSpot, f.TargetSpotCapacity}} {
		have := fleetUnits(f, m.market)

		for i := len(f.Instances) - 1; i >= 0; i-- {
			inst := f.Instances[i]
			if inst.Market != m.market || have-int64(inst.Weight) < int64(m.target) {
				continue
			}

			have -= int64(inst.Weight)
			c.RetiredInstanceHours += nodeHours(c, inst, now)

			f.Instances = append(f.Instances[:i], f.Instances[i+1:]...)
		}

		typ := preferredType(f.InstanceTypeConfigs)

		for have < int64(m.target) {
			inst := s.newInstance(c, others+len(f.Instances), now)
			inst.FleetID = f.ID
			inst.InstanceType = deref(typ.InstanceType)
			inst.Market = m.market
			inst.Weight = *typ.WeightedCapacity
			f.Instances = append(f.Instances, inst)
			have += int64(inst.Weight)
		}
	}

	sumFleetCapacity(f)
}

// fleetUnits returns the capacity units of a fleet's nodes in one market.
func fleetUnits(f *driver.InstanceFleet, market string) int64 {
	var units int64

	for _, inst := range f.Instances {
		if inst.Market == market {
			units += int64(inst.Weight)
		}
	}

	return units
}

// sumFleetCapacity recomputes the provisioned capacities from running nodes.
func sumFleetCapacity(f *driver.InstanceFleet) {
	var onDemand, spot int64

	for _, inst := range f.Instances {
		switch {
		case inst.State != nodeRunning:
		case inst.Market == marketSpot:
			spot += int64(inst.Weight)
		default:
			onDemand += int64(inst.Weight)
		}
	}

	f.ProvisionedOnDemandCapacity = int32(min(onDemand, math.MaxInt32))
	f.ProvisionedSpotCapacity = int32(min(spot, math.MaxInt32))
}

// preferredType picks the type a fleet provisions: the one with the lowest
// Priority value when priorities are set, otherwise the first listed.
func preferredType(types []driver.InstanceTypeConfig) *driver.InstanceTypeConfig {
	best := &types[0]

	for i := range types {
		p := types[i].Priority
		if p != nil && (best.Priority == nil || *p < *best.Priority) {
			best = &types[i]
		}
	}

	return best
}

func findFleet(c *driver.Cluster, id string) *driver.InstanceFleet {
	for _, f := range c.InstanceFleets {
		if f.ID == id {
			return f
		}
	}

	return nil
}

// AddInstanceFleet adds a fleet to a live instance-fleet cluster and returns
// the cluster and the new fleet's id.
func (s *Mock) AddInstanceFleet(
	ctx context.Context, clusterID string, cfg *driver.InstanceFleetConfig,
) (result *driver.Cluster, fleetID string, err error) {
	if cfg == nil {
		return nil, "", nullMember("instanceFleet")
	}

	if verr := validateFleet(cfg); verr != nil {
		return nil, "", verr
	}

	_, now, done := s.begin(ctx)
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, "", err
	}

	if err := requireCollection(c, collectionFleet); err != nil {
		return nil, "", err
	}

	for _, f := range c.InstanceFleets {
		if f.FleetType == cfg.InstanceFleetType {
			return nil, "", cerrors.Newf(cerrors.InvalidArgument,
				"The cluster already has a %s instance fleet.", cfg.InstanceFleetType)
		}
	}

	f := s.buildFleet(c, cfg, now)
	c.InstanceFleets = append(c.InstanceFleets, f)
	s.saveCluster(c)

	return viewCluster(c, now), f.ID, nil
}

// ModifyInstanceFleet changes a fleet's target capacities, instance types or
// resize settings. The new targets are provisioned at once.
func (s *Mock) ModifyInstanceFleet(ctx context.Context, clusterID string, cfg *driver.InstanceFleetModifyConfig) error {
	if cfg == nil {
		return nullMember("instanceFleet")
	}

	_, now, done := s.begin(ctx)
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return err
	}

	if err := requireCollection(c, collectionFleet); err != nil {
		return err
	}

	f := findFleet(c, deref(cfg.InstanceFleetID))
	if f == nil {
		return cerrors.Newf(cerrors.InvalidArgument, "Instance fleet id '%s' is not valid.", deref(cfg.InstanceFleetID))
	}

	if err := modifyFleet(f, cfg); err != nil {
		return err
	}

	s.fillFleet(c, f, now)
	s.saveCluster(c)

	return nil
}

// modifyFleet validates and applies a modification to f, a working copy that is
// dropped when an error is returned.
func modifyFleet(f *driver.InstanceFleet, cfg *driver.InstanceFleetModifyConfig) error {
	if cfg.TargetOnDemandCapacity != nil {
		f.TargetOnDemandCapacity = *cfg.TargetOnDemandCapacity
	}

	if cfg.TargetSpotCapacity != nil {
		f.TargetSpotCapacity = *cfg.TargetSpotCapacity
	}

	if cfg.Context != nil {
		f.Context = *cfg.Context
	}

	if cfg.ResizeSpecifications != nil {
		f.ResizeSpecifications = clonePtr(cfg.ResizeSpecifications)
	}

	if len(cfg.InstanceTypeConfigs) > 0 {
		if err := validateFleetTypes(f.FleetType, cfg.InstanceTypeConfigs, f.LaunchSpecifications); err != nil {
			return err
		}

		f.InstanceTypeConfigs = storedTypeConfigs(cfg.InstanceTypeConfigs)
	}

	return validateFleetTargets(f.FleetType, f.TargetOnDemandCapacity, f.TargetSpotCapacity, f.InstanceTypeConfigs)
}

// ListInstanceFleets returns a page of a cluster's instance fleets.
func (s *Mock) ListInstanceFleets(ctx context.Context, clusterID, marker string) ([]*driver.InstanceFleet, string, error) {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, "", notFound(clusterID)
	}

	if err := requireCollection(c, collectionFleet); err != nil {
		return nil, "", err
	}

	out := make([]*driver.InstanceFleet, 0, len(c.InstanceFleets))
	for _, f := range c.InstanceFleets {
		out = append(out, describeFleet(copyFleet(f)))
	}

	return listPage(out, func(f *driver.InstanceFleet) []string { return []string{f.ID} }, pagination.Ascending, marker, pageSize)
}

// validateFleets checks the fleets of a RunJobFlow request.
func validateFleets(fleets []driver.InstanceFleetConfig, releaseLabel string) error {
	if !supportsFleets(releaseLabel) {
		return validationErrorf("Instance fleets are not supported on release %s.", releaseLabel)
	}

	seen := map[string]bool{}

	for i := range fleets {
		if err := validateFleet(&fleets[i]); err != nil {
			return err
		}

		role := fleets[i].InstanceFleetType
		if seen[role] {
			return validationErrorf("A cluster can have only one %s instance fleet.", role)
		}

		seen[role] = true
	}

	if !seen[roleMaster] {
		return validationErrorf("A cluster needs a %s instance fleet.", roleMaster)
	}

	return nil
}

func validateFleet(cfg *driver.InstanceFleetConfig) error {
	if cfg.InstanceFleetType == "" {
		return nullMember("instanceFleetType")
	}

	if err := validateEnum("instanceFleetType", cfg.InstanceFleetType, roleMaster, roleCore, roleTask); err != nil {
		return err
	}

	if err := validateFleetTypes(cfg.InstanceFleetType, cfg.InstanceTypeConfigs, cfg.LaunchSpecifications); err != nil {
		return err
	}

	onDemand, spot := derefInt32(cfg.TargetOnDemandCapacity), derefInt32(cfg.TargetSpotCapacity)
	if onDemand == 0 && spot == 0 {
		return validationErrorf("At least one of TargetOnDemandCapacity and TargetSpotCapacity must be greater than 0 "+
			"for the %s instance fleet.", cfg.InstanceFleetType)
	}

	return validateFleetTargets(cfg.InstanceFleetType, onDemand, spot, cfg.InstanceTypeConfigs)
}

func validateFleetTypes(
	role string, types []driver.InstanceTypeConfig, launch *driver.InstanceFleetProvisioningSpecifications,
) error {
	limit := maxFleetTypes
	if usesAllocationStrategy(launch) {
		limit = maxFleetTypesAllocation
	}

	if len(types) == 0 || len(types) > limit {
		return validationErrorf("The %s instance fleet must have between 1 and %d instance types, got %d.", role, limit, len(types))
	}

	for i := range types {
		if deref(types[i].InstanceType) == "" {
			return nullMember("instanceType")
		}

		w := types[i].WeightedCapacity
		if w != nil && (*w < 1 || (role == roleMaster && *w != 1)) {
			return validationErrorf("WeightedCapacity %d of instance type %s is not valid for the %s instance fleet.",
				*w, *types[i].InstanceType, role)
		}
	}

	return nil
}

func usesAllocationStrategy(launch *driver.InstanceFleetProvisioningSpecifications) bool {
	if launch == nil {
		return false
	}

	od, spot := launch.OnDemandSpecification, launch.SpotSpecification

	return (od != nil && od.AllocationStrategy != "") || (spot != nil && spot.AllocationStrategy != "")
}

func validateFleetTargets(role string, onDemand, spot int32, types []driver.InstanceTypeConfig) error {
	if onDemand < 0 || spot < 0 {
		return validationErrorf("Target capacities of the %s instance fleet can't be negative.", role)
	}

	if role == roleMaster && int64(onDemand)+int64(spot) != 1 {
		return validationErrorf("Exactly one of TargetOnDemandCapacity and TargetSpotCapacity must be 1 for the %s instance fleet.",
			roleMaster)
	}

	weight := int64(1)
	if w := preferredType(types).WeightedCapacity; w != nil {
		weight = int64(*w)
	}

	if nodes := (int64(onDemand)+weight-1)/weight + (int64(spot)+weight-1)/weight; nodes > maxFleetInstances {
		return validationErrorf("The target capacities of the %s instance fleet need %d instances; the limit is %d.",
			role, nodes, maxFleetInstances)
	}

	return nil
}
