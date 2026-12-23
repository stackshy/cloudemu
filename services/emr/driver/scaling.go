package driver

// ManagedScalingPolicy models ManagedScalingPolicy.
type ManagedScalingPolicy struct {
	ComputeLimits               *ComputeLimits `json:"ComputeLimits,omitempty"`
	ScalingStrategy             string         `json:"ScalingStrategy,omitempty"`
	UtilizationPerformanceIndex *int32         `json:"UtilizationPerformanceIndex,omitempty"`
}

// ComputeLimits models ComputeLimits.
type ComputeLimits struct {
	UnitType                     string `json:"UnitType"`
	MinimumCapacityUnits         *int32 `json:"MinimumCapacityUnits"`
	MaximumCapacityUnits         *int32 `json:"MaximumCapacityUnits"`
	MaximumOnDemandCapacityUnits *int32 `json:"MaximumOnDemandCapacityUnits,omitempty"`
	MaximumCoreCapacityUnits     *int32 `json:"MaximumCoreCapacityUnits,omitempty"`
}

// AutoScalingPolicy models AutoScalingPolicy: the custom scaling rules of one
// CORE or TASK instance group.
type AutoScalingPolicy struct {
	Constraints *ScalingConstraints `json:"Constraints"`
	Rules       []ScalingRule       `json:"Rules"`
}

// ScalingConstraints models ScalingConstraints.
type ScalingConstraints struct {
	MinCapacity *int32 `json:"MinCapacity"`
	MaxCapacity *int32 `json:"MaxCapacity"`
}

// ScalingRule models ScalingRule.
type ScalingRule struct {
	Name        *string         `json:"Name"`
	Description *string         `json:"Description,omitempty"`
	Action      *ScalingAction  `json:"Action"`
	Trigger     *ScalingTrigger `json:"Trigger"`
}

// ScalingAction models ScalingAction.
type ScalingAction struct {
	Market                           string                            `json:"Market,omitempty"`
	SimpleScalingPolicyConfiguration *SimpleScalingPolicyConfiguration `json:"SimpleScalingPolicyConfiguration"`
}

// SimpleScalingPolicyConfiguration models SimpleScalingPolicyConfiguration.
type SimpleScalingPolicyConfiguration struct {
	AdjustmentType    string `json:"AdjustmentType,omitempty"`
	ScalingAdjustment *int32 `json:"ScalingAdjustment"`
	CoolDown          *int32 `json:"CoolDown,omitempty"`
}

// ScalingTrigger models ScalingTrigger.
type ScalingTrigger struct {
	CloudWatchAlarmDefinition *CloudWatchAlarmDefinition `json:"CloudWatchAlarmDefinition"`
}

// CloudWatchAlarmDefinition models CloudWatchAlarmDefinition.
type CloudWatchAlarmDefinition struct {
	ComparisonOperator string            `json:"ComparisonOperator"`
	EvaluationPeriods  *int32            `json:"EvaluationPeriods,omitempty"`
	MetricName         *string           `json:"MetricName"`
	Namespace          *string           `json:"Namespace,omitempty"`
	Period             *int32            `json:"Period"`
	Statistic          string            `json:"Statistic,omitempty"`
	Threshold          *float64          `json:"Threshold"`
	Unit               string            `json:"Unit,omitempty"`
	Dimensions         []MetricDimension `json:"Dimensions,omitempty"`
}

// MetricDimension models MetricDimension.
type MetricDimension struct {
	Key   *string `json:"Key,omitempty"`
	Value *string `json:"Value,omitempty"`
}
