package driver

import "time"

// InstanceFleet is a set of EC2 instances of mixed types within a cluster. It
// is provisioned against target capacities rather than an instance count.
type InstanceFleet struct {
	ID                          string
	Name                        string
	FleetType                   string // MASTER / CORE / TASK
	Context                     string
	TargetOnDemandCapacity      int32
	TargetSpotCapacity          int32
	ProvisionedOnDemandCapacity int32
	ProvisionedSpotCapacity     int32
	InstanceTypeConfigs         []InstanceTypeConfig
	LaunchSpecifications        *InstanceFleetProvisioningSpecifications
	ResizeSpecifications        *InstanceFleetResizingSpecifications
	State                       string
	Created                     time.Time
	Ready                       *time.Time
	End                         *time.Time
	Instances                   []*Instance
	StateChangeCode             string
	StateChangeMessage          string
}

// InstanceFleetConfig models InstanceFleetConfig.
type InstanceFleetConfig struct {
	Name                   *string                                  `json:"Name"`
	InstanceFleetType      string                                   `json:"InstanceFleetType"`
	Context                *string                                  `json:"Context"`
	TargetOnDemandCapacity *int32                                   `json:"TargetOnDemandCapacity"`
	TargetSpotCapacity     *int32                                   `json:"TargetSpotCapacity"`
	InstanceTypeConfigs    []InstanceTypeConfig                     `json:"InstanceTypeConfigs"`
	LaunchSpecifications   *InstanceFleetProvisioningSpecifications `json:"LaunchSpecifications"`
	ResizeSpecifications   *InstanceFleetResizingSpecifications     `json:"ResizeSpecifications"`
}

// InstanceFleetModifyConfig models InstanceFleetModifyConfig. A nil member
// leaves that setting as it is.
type InstanceFleetModifyConfig struct {
	InstanceFleetID        *string                              `json:"InstanceFleetId"`
	Context                *string                              `json:"Context"`
	TargetOnDemandCapacity *int32                               `json:"TargetOnDemandCapacity"`
	TargetSpotCapacity     *int32                               `json:"TargetSpotCapacity"`
	InstanceTypeConfigs    []InstanceTypeConfig                 `json:"InstanceTypeConfigs"`
	ResizeSpecifications   *InstanceFleetResizingSpecifications `json:"ResizeSpecifications"`
}

// InstanceTypeConfig models InstanceTypeConfig.
type InstanceTypeConfig struct {
	InstanceType                        *string           `json:"InstanceType"`
	WeightedCapacity                    *int32            `json:"WeightedCapacity,omitempty"`
	BidPrice                            *string           `json:"BidPrice,omitempty"`
	BidPriceAsPercentageOfOnDemandPrice *float64          `json:"BidPriceAsPercentageOfOnDemandPrice,omitempty"`
	Priority                            *float64          `json:"Priority,omitempty"`
	CustomAmiID                         *string           `json:"CustomAmiId,omitempty"`
	Configurations                      []Configuration   `json:"Configurations,omitempty"`
	EbsConfiguration                    *EbsConfiguration `json:"EbsConfiguration,omitempty"`
	// EbsBlockDevices are the volumes EbsConfiguration gives each instance. They
	// are worked out when the fleet is read and are no part of a request.
	EbsBlockDevices []EbsBlockDevice `json:"-"`
}

// InstanceFleetProvisioningSpecifications models the type of that name.
type InstanceFleetProvisioningSpecifications struct {
	OnDemandSpecification *OnDemandSpecification `json:"OnDemandSpecification,omitempty"`
	SpotSpecification     *SpotSpecification     `json:"SpotSpecification,omitempty"`
}

// InstanceFleetResizingSpecifications models the type of that name.
type InstanceFleetResizingSpecifications struct {
	OnDemandResizeSpecification *OnDemandSpecification `json:"OnDemandResizeSpecification,omitempty"`
	SpotResizeSpecification     *SpotSpecification     `json:"SpotResizeSpecification,omitempty"`
}

// OnDemandSpecification carries the members of OnDemandProvisioningSpecification
// and OnDemandResizingSpecification.
type OnDemandSpecification struct {
	AllocationStrategy         string                              `json:"AllocationStrategy,omitempty"`
	TimeoutDurationMinutes     *int32                              `json:"TimeoutDurationMinutes,omitempty"`
	CapacityReservationOptions *OnDemandCapacityReservationOptions `json:"CapacityReservationOptions,omitempty"`
}

// SpotSpecification carries the members of SpotProvisioningSpecification and
// SpotResizingSpecification.
type SpotSpecification struct {
	AllocationStrategy     string `json:"AllocationStrategy,omitempty"`
	TimeoutAction          string `json:"TimeoutAction,omitempty"`
	TimeoutDurationMinutes *int32 `json:"TimeoutDurationMinutes,omitempty"`
	BlockDurationMinutes   *int32 `json:"BlockDurationMinutes,omitempty"`
}

// OnDemandCapacityReservationOptions models the type of that name.
type OnDemandCapacityReservationOptions struct {
	UsageStrategy                       string  `json:"UsageStrategy,omitempty"`
	CapacityReservationPreference       string  `json:"CapacityReservationPreference,omitempty"`
	CapacityReservationResourceGroupArn *string `json:"CapacityReservationResourceGroupArn,omitempty"`
}
