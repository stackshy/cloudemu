package emr

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// Scaling policies are stored, validated and reported. They never resize a
// cluster: that needs YARN load, which nothing here produces.

const (
	unitFleet     = "InstanceFleetUnits"
	unitInstances = "Instances"
	unitVCPU      = "VCPU"

	strategyAdvanced = "ADVANCED"

	maxPerformanceIndex = 100

	// clusterIDPlaceholder in an alarm dimension stands for the cluster's own id.
	clusterIDPlaceholder = "${emr.clusterId}"
)

// PutManagedScalingPolicy creates or replaces a cluster's managed scaling policy.
func (s *Mock) PutManagedScalingPolicy(ctx context.Context, clusterID string, p *driver.ManagedScalingPolicy) error {
	if p == nil {
		return nullMember("managedScalingPolicy")
	}

	_, _, done := s.begin(ctx)
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return err
	}

	if err := validateManagedScaling(p, c.ReleaseLabel, c.InstanceCollectionType); err != nil {
		return err
	}

	c.ManagedScaling = clonePtr(p)
	s.saveCluster(c)

	return nil
}

// GetManagedScalingPolicy returns a cluster's managed scaling policy, nil when
// it has none.
func (s *Mock) GetManagedScalingPolicy(ctx context.Context, clusterID string) (*driver.ManagedScalingPolicy, error) {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	return clonePtr(c.ManagedScaling), nil
}

// RemoveManagedScalingPolicy removes a cluster's managed scaling policy.
func (s *Mock) RemoveManagedScalingPolicy(ctx context.Context, clusterID string) error {
	_, _, done := s.begin(ctx)
	defer done()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return notFound(clusterID)
	}

	c.ManagedScaling = nil
	s.saveCluster(c)

	return nil
}

func validateManagedScaling(p *driver.ManagedScalingPolicy, releaseLabel, collection string) error {
	if !supportsManagedScaling(releaseLabel) {
		return validationErrorf("Managed scaling is not supported on release %s.", releaseLabel)
	}

	if err := validateEnum("scalingStrategy", p.ScalingStrategy, "DEFAULT", strategyAdvanced); err != nil {
		return err
	}

	if i := p.UtilizationPerformanceIndex; i != nil {
		if p.ScalingStrategy != strategyAdvanced {
			return validationErrorf("UtilizationPerformanceIndex can only be set with ScalingStrategy %s.", strategyAdvanced)
		}

		if *i < 1 || *i > maxPerformanceIndex {
			return validationErrorf("UtilizationPerformanceIndex must be between 1 and %d, got %d.", maxPerformanceIndex, *i)
		}
	}

	return validateComputeLimits(p.ComputeLimits, collection)
}

func validateComputeLimits(l *driver.ComputeLimits, collection string) error {
	switch {
	case l == nil:
		return nil
	case l.UnitType == "":
		return nullMember("managedScalingPolicy.computeLimits.unitType")
	case l.MinimumCapacityUnits == nil:
		return nullMember("managedScalingPolicy.computeLimits.minimumCapacityUnits")
	case l.MaximumCapacityUnits == nil:
		return nullMember("managedScalingPolicy.computeLimits.maximumCapacityUnits")
	}

	if err := validateEnum("managedScalingPolicy.computeLimits.unitType", l.UnitType,
		unitFleet, unitInstances, unitVCPU); err != nil {
		return err
	}

	if err := validateUnitCollection(l.UnitType, collection); err != nil {
		return err
	}

	if *l.MinimumCapacityUnits < 0 || *l.MinimumCapacityUnits > *l.MaximumCapacityUnits {
		return validationErrorf("MinimumCapacityUnits (%d) must be between 0 and MaximumCapacityUnits (%d).",
			*l.MinimumCapacityUnits, *l.MaximumCapacityUnits)
	}

	return nil
}

// validateUnitCollection checks that a limit is measured the way the cluster's
// nodes are: in fleet units for instance fleets, and in instances or vCPU cores
// for instance groups.
func validateUnitCollection(unit, collection string) error {
	switch {
	case collection == collectionFleet && unit != unitFleet:
		return validationErrorf("UnitType %s is not valid for a cluster that uses instance fleets. Use %s.", unit, unitFleet)
	case collection != collectionFleet && unit == unitFleet:
		return validationErrorf("UnitType %s is not valid for a cluster that uses instance groups. Use %s or %s.",
			unit, unitInstances, unitVCPU)
	default:
		return nil
	}
}

// PutAutoScalingPolicy creates or replaces the automatic scaling policy of a
// CORE or TASK instance group. It returns the cluster and the updated group.
func (s *Mock) PutAutoScalingPolicy(
	ctx context.Context, clusterID, groupID string, p *driver.AutoScalingPolicy,
) (result *driver.Cluster, group *driver.InstanceGroup, err error) {
	if p == nil {
		return nil, nil, nullMember("autoScalingPolicy")
	}

	_, now, done := s.begin(ctx)
	defer done()

	c, g, err := s.scalableGroup(clusterID, groupID)
	if err != nil {
		return nil, nil, err
	}

	if err := validateAutoScaling(g.GroupType, p); err != nil {
		return nil, nil, err
	}

	g.AutoScaling = storedAutoScaling(c.ID, p)
	s.saveCluster(c)

	return viewCluster(c, now), viewGroup(g), nil
}

// RemoveAutoScalingPolicy removes the automatic scaling policy of an instance
// group.
func (s *Mock) RemoveAutoScalingPolicy(ctx context.Context, clusterID, groupID string) error {
	_, _, done := s.begin(ctx)
	defer done()

	c, g, err := s.scalableGroup(clusterID, groupID)
	if err != nil {
		return err
	}

	g.AutoScaling = nil

	s.saveCluster(c)

	return nil
}

// scalableGroup returns a copy of a live cluster and its group with the given
// id. The caller holds the provider mutex.
func (s *Mock) scalableGroup(clusterID, groupID string) (*driver.Cluster, *driver.InstanceGroup, error) {
	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, nil, err
	}

	if err := requireCollection(c, collectionGroup); err != nil {
		return nil, nil, err
	}

	g := findGroup(c, groupID)
	if g == nil {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "Instance group id '%s' is not valid.", groupID)
	}

	return c, g, nil
}

// Documented defaults of a scaling rule.
const (
	defaultAlarmNamespace  = "AWS/ElasticMapReduce"
	defaultAlarmStatistic  = "AVERAGE"
	defaultAdjustmentType  = "CHANGE_IN_CAPACITY"
	defaultAlarmDimension  = "JobFlowId"
	defaultEvaluationCount = 1
)

// storedAutoScaling copies a validated policy with its defaults filled in and
// the cluster-id placeholder resolved.
func storedAutoScaling(clusterID string, in *driver.AutoScalingPolicy) *driver.AutoScalingPolicy {
	p := clonePtr(in)

	for i := range p.Rules {
		action := p.Rules[i].Action.SimpleScalingPolicyConfiguration
		if action.AdjustmentType == "" {
			action.AdjustmentType = defaultAdjustmentType
		}

		if action.CoolDown == nil {
			action.CoolDown = int32Ptr(0)
		}

		alarm := p.Rules[i].Trigger.CloudWatchAlarmDefinition
		fillAlarmDefaults(alarm)

		for j := range alarm.Dimensions {
			if v := alarm.Dimensions[j].Value; v != nil {
				alarm.Dimensions[j].Value = strPtr(strings.ReplaceAll(*v, clusterIDPlaceholder, clusterID))
			}
		}
	}

	return p
}

func fillAlarmDefaults(alarm *driver.CloudWatchAlarmDefinition) {
	if alarm.Namespace == nil {
		alarm.Namespace = strPtr(defaultAlarmNamespace)
	}

	if alarm.Statistic == "" {
		alarm.Statistic = defaultAlarmStatistic
	}

	if alarm.EvaluationPeriods == nil {
		alarm.EvaluationPeriods = int32Ptr(defaultEvaluationCount)
	}

	if len(alarm.Dimensions) == 0 {
		alarm.Dimensions = []driver.MetricDimension{
			{Key: strPtr(defaultAlarmDimension), Value: strPtr(clusterIDPlaceholder)},
		}
	}
}

// validateGroupPolicies checks the scaling policies of new instance groups.
func validateGroupPolicies(groups []driver.InstanceGroupConfigInput) error {
	for i := range groups {
		if p := groups[i].AutoScalingPolicy; p != nil {
			if err := validateAutoScaling(groupTypeOrDefault(groups[i].InstanceRole), p); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateAutoScaling(role string, p *driver.AutoScalingPolicy) error {
	if role == roleMaster {
		return validationErrorf("An automatic scaling policy can only be attached to a %s or %s instance group.", roleCore, roleTask)
	}

	c := p.Constraints
	if c == nil || c.MinCapacity == nil || c.MaxCapacity == nil {
		return nullMember("autoScalingPolicy.constraints")
	}

	if *c.MinCapacity < 0 || *c.MinCapacity > *c.MaxCapacity {
		return validationErrorf("MinCapacity (%d) must be between 0 and MaxCapacity (%d).", *c.MinCapacity, *c.MaxCapacity)
	}

	if len(p.Rules) == 0 {
		return nullMember("autoScalingPolicy.rules")
	}

	for i := range p.Rules {
		if err := validateScalingRule(&p.Rules[i]); err != nil {
			return err
		}
	}

	return nil
}

func validateScalingRule(r *driver.ScalingRule) error {
	if deref(r.Name) == "" {
		return nullMember("autoScalingPolicy.rules.name")
	}

	if r.Action == nil || r.Action.SimpleScalingPolicyConfiguration == nil {
		return nullMember("autoScalingPolicy.rules.action")
	}

	if r.Trigger == nil || r.Trigger.CloudWatchAlarmDefinition == nil {
		return nullMember("autoScalingPolicy.rules.trigger")
	}

	action := r.Action.SimpleScalingPolicyConfiguration
	if action.ScalingAdjustment == nil {
		return nullMember("autoScalingPolicy.rules.action.simpleScalingPolicyConfiguration.scalingAdjustment")
	}

	if err := validateEnum("adjustmentType", action.AdjustmentType,
		defaultAdjustmentType, "PERCENT_CHANGE_IN_CAPACITY", "EXACT_CAPACITY"); err != nil {
		return err
	}

	return validateScalingAlarm(r.Trigger.CloudWatchAlarmDefinition)
}

func validateScalingAlarm(a *driver.CloudWatchAlarmDefinition) error {
	const member = "autoScalingPolicy.rules.trigger.cloudWatchAlarmDefinition."

	switch {
	case a.MetricName == nil:
		return nullMember(member + "metricName")
	case a.Threshold == nil:
		return nullMember(member + "threshold")
	case a.Period == nil:
		return nullMember(member + "period")
	case a.ComparisonOperator == "":
		return nullMember(member + "comparisonOperator")
	}

	if err := validateEnum(member+"comparisonOperator", a.ComparisonOperator,
		"GREATER_THAN_OR_EQUAL", "GREATER_THAN", "LESS_THAN", "LESS_THAN_OR_EQUAL"); err != nil {
		return err
	}

	return validateEnum(member+"statistic", a.Statistic,
		"SAMPLE_COUNT", defaultAlarmStatistic, "SUM", "MINIMUM", "MAXIMUM")
}
