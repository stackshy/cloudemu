package driver

import "time"

// Application is an installed EMR application (name/version, e.g. Spark 3.5.0).
type Application struct {
	Name    string
	Version string
	Args    []string
}

// KeyValue is a Hadoop step property.
type KeyValue struct {
	Key   string
	Value string
}

// Tag is a user resource tag.
type Tag struct {
	Key   string
	Value string
}

// Step is a cluster step (a submitted job). By default a step runs to completion
// the moment it is submitted; with asynchronous settling enabled it walks
// PENDING, RUNNING and COMPLETED on the provider clock.
type Step struct {
	ID              string
	Name            string
	Jar             string
	MainClass       string
	Args            []string
	Properties      []KeyValue
	ActionOnFailure string
	State           string
	Submitted       time.Time
	// Started and Ended are nil until the step reaches that point.
	Started *time.Time
	Ended   *time.Time
	// DueAt is when the step leaves its RUNNING or CANCEL_PENDING state.
	DueAt *time.Time
	// ExecutionRoleArn is the runtime role the step was submitted with.
	ExecutionRoleArn string
}

// Configuration is an application configuration: a classification such as
// spark-defaults, its properties, and nested configurations.
type Configuration struct {
	Classification string            `json:"Classification,omitempty"`
	Properties     map[string]string `json:"Properties,omitempty"`
	Configurations []Configuration   `json:"Configurations,omitempty"`
}

// Cluster is a JobFlow: the unit RunJobFlow creates and TerminateJobFlows tears
// down.
type Cluster struct {
	ID                       string
	Name                     string
	ARN                      string
	ReleaseLabel             string
	LogURI                   string
	ServiceRole              string
	JobFlowRole              string
	SecurityConfiguration    string
	MasterPublicDNS          string
	Ec2SubnetID              string
	Ec2KeyName               string
	MasterInstanceType       string
	InstanceCount            int32
	KeepAlive                bool
	TerminationProtected     bool
	VisibleToAll             bool
	UnhealthyNodeReplacement bool
	AutoTerminate            bool
	State                    string
	StateChangeCode          string
	StateChangeMessage       string
	Creation                 time.Time
	Ready                    time.Time
	End                      *time.Time
	Applications             []Application
	Tags                     []Tag
	Steps                    []*Step
	InstanceGroups           []*InstanceGroup
	BootstrapActions         []BootstrapAction
	IdleTimeout              *int64
	StepConcurrency          int32
	Configurations           []Configuration

	ClusterOptions

	// InstanceCollectionType is INSTANCE_GROUP or INSTANCE_FLEET.
	InstanceCollectionType string
	InstanceFleets         []*InstanceFleet
	ManagedScaling         *ManagedScalingPolicy

	// NormalizedInstanceHours is the m1.small-equivalent hours used up to the
	// moment the cluster was read.
	NormalizedInstanceHours int32
	// RetiredInstanceHours is the share of NormalizedInstanceHours contributed by
	// nodes a resize already removed.
	RetiredInstanceHours float64

	// PhaseDuration is how long the cluster dwells in STARTING, BOOTSTRAPPING and
	// TERMINATING, and StepDuration how long a step runs. Both are zero unless
	// asynchronous settling was enabled when the cluster was created.
	PhaseDuration time.Duration
	StepDuration  time.Duration
	// DueAt is when the cluster leaves STARTING, BOOTSTRAPPING or TERMINATING, or
	// when a transient one whose steps are done leaves RUNNING.
	DueAt *time.Time
	// RunningSeen is when DescribeCluster first reported the current RUNNING
	// state, nil when it has not.
	RunningSeen *time.Time
}

// ClusterOptions are the RunJobFlow settings EMR stores and reports back on
// DescribeCluster without acting on them here.
type ClusterOptions struct {
	AutoScalingRole         string
	CustomAmiID             string
	RepoUpgradeOnBoot       string
	ScaleDownBehavior       string
	OSReleaseLabel          string
	LogEncryptionKmsKeyID   string
	RequestedAmiVersion     string
	RunningAmiVersion       string
	EbsRootVolumeSize       *int32
	EbsRootVolumeIops       *int32
	EbsRootVolumeThroughput *int32
	ExtendedSupport         *bool
	SessionEnabled          *bool
	KerberosAttributes      *KerberosAttributes
	PlacementGroups         []PlacementGroupConfig
	MonitoringConfiguration *MonitoringConfiguration

	AvailabilityZone               string
	RequestedAvailabilityZones     []string
	RequestedSubnetIDs             []string
	EmrManagedMasterSecurityGroup  string
	EmrManagedSlaveSecurityGroup   string
	ServiceAccessSecurityGroup     string
	AdditionalMasterSecurityGroups []string
	AdditionalSlaveSecurityGroups  []string
}

// InstanceGroup is a set of like-configured EC2 instances (MASTER/CORE/TASK)
// within a cluster. RunJobFlow and AddInstanceGroups create them;
// ModifyInstanceGroups resizes them.
type InstanceGroup struct {
	ID           string
	Name         string
	GroupType    string // MASTER / CORE / TASK
	InstanceType string
	Market       string
	BidPrice     string
	Requested    int32
	Running      int32
	State        string
	Created      time.Time
	Ready        *time.Time
	End          *time.Time
	Instances    []*Instance

	CustomAmiID string
	// Configurations are the group's own application configurations.
	// ConfigurationsVersion counts its reconfigurations.
	Configurations        []Configuration
	ConfigurationsVersion int64
	EbsConfiguration      *EbsConfiguration
	AutoScaling           *AutoScalingPolicy

	StateChangeCode    string
	StateChangeMessage string

	// The members below are worked out when the group is read.

	// EbsBlockDevices are the volumes EbsConfiguration gives each instance.
	EbsBlockDevices []EbsBlockDevice
	// AutoScalingState is the state of AutoScaling, empty without a policy.
	AutoScalingState string
	// LastAppliedConfigurations and LastAppliedConfigurationsVersion are the last
	// configurations that took effect.
	LastAppliedConfigurations        []Configuration
	LastAppliedConfigurationsVersion int64
}

// Instance is one EC2 node belonging to an instance group or an instance fleet.
type Instance struct {
	ID            string
	Ec2InstanceID string
	GroupID       string
	InstanceType  string
	Market        string
	PrivateDNS    string
	PrivateIP     string
	State         string
	Created       time.Time
	Ready         *time.Time
	End           *time.Time
	// FleetID and Weight are set on instance-fleet nodes: the owning fleet and
	// the capacity units the node provides.
	FleetID string
	Weight  int32

	StateChangeCode    string
	StateChangeMessage string
}

// BootstrapAction is a script run on cluster nodes before Hadoop starts.
type BootstrapAction struct {
	Name       string
	ScriptPath string
	Args       []string
}

// SecurityConfig is a named, JSON-bodied EMR security configuration. It is a
// standalone control-plane object (not owned by any cluster): CreateSecurityConfiguration
// stores one, RunJobFlow references it by name via Cluster.SecurityConfiguration.
type SecurityConfig struct {
	Name    string
	Config  string
	Created time.Time
}

// RunJobFlowInput models RunJobFlowInput the backend
// reads.
type RunJobFlowInput struct {
	Name                     *string                      `json:"Name"`
	ReleaseLabel             *string                      `json:"ReleaseLabel"`
	LogURI                   *string                      `json:"LogUri"`
	ServiceRole              *string                      `json:"ServiceRole"`
	JobFlowRole              *string                      `json:"JobFlowRole"`
	SecurityConfiguration    *string                      `json:"SecurityConfiguration"`
	VisibleToAllUsers        *bool                        `json:"VisibleToAllUsers"`
	UnhealthyNodeReplacement *bool                        `json:"UnhealthyNodeReplacement"`
	Instances                *JobFlowInstancesConfig      `json:"Instances"`
	Applications             []ApplicationInput           `json:"Applications"`
	Tags                     []TagInput                   `json:"Tags"`
	Steps                    []StepConfig                 `json:"Steps"`
	BootstrapActions         []BootstrapActionConfigInput `json:"BootstrapActions"`
	AutoTerminationPolicy    *AutoTerminationPolicy       `json:"AutoTerminationPolicy"`
	StepConcurrencyLevel     *int32                       `json:"StepConcurrencyLevel"`
	StepExecutionRoleArn     *string                      `json:"StepExecutionRoleArn"`
	ManagedScalingPolicy     *ManagedScalingPolicy        `json:"ManagedScalingPolicy"`
	AutoScalingRole          *string                      `json:"AutoScalingRole"`
	CustomAmiID              *string                      `json:"CustomAmiId"`
	RepoUpgradeOnBoot        string                       `json:"RepoUpgradeOnBoot"`
	ScaleDownBehavior        string                       `json:"ScaleDownBehavior"`
	OSReleaseLabel           *string                      `json:"OSReleaseLabel"`
	LogEncryptionKmsKeyID    *string                      `json:"LogEncryptionKmsKeyId"`
	AmiVersion               *string                      `json:"AmiVersion"`
	EbsRootVolumeSize        *int32                       `json:"EbsRootVolumeSize"`
	EbsRootVolumeIops        *int32                       `json:"EbsRootVolumeIops"`
	EbsRootVolumeThroughput  *int32                       `json:"EbsRootVolumeThroughput"`
	ExtendedSupport          *bool                        `json:"ExtendedSupport"`
	SessionEnabled           *bool                        `json:"SessionEnabled"`
	Configurations           []Configuration              `json:"Configurations"`
	KerberosAttributes       *KerberosAttributes          `json:"KerberosAttributes"`
	PlacementGroupConfigs    []PlacementGroupConfig       `json:"PlacementGroupConfigs"`
	MonitoringConfiguration  *MonitoringConfiguration     `json:"MonitoringConfiguration"`
}

// JobFlowInstancesConfig models
// JobFlowInstancesConfig.
type JobFlowInstancesConfig struct {
	Ec2SubnetID                 *string                    `json:"Ec2SubnetId"`
	Ec2KeyName                  *string                    `json:"Ec2KeyName"`
	MasterInstanceType          *string                    `json:"MasterInstanceType"`
	SlaveInstanceType           *string                    `json:"SlaveInstanceType"`
	InstanceCount               *int32                     `json:"InstanceCount"`
	KeepJobFlowAliveWhenNoSteps *bool                      `json:"KeepJobFlowAliveWhenNoSteps"`
	TerminationProtected        *bool                      `json:"TerminationProtected"`
	InstanceGroups              []InstanceGroupConfigInput `json:"InstanceGroups"`
	InstanceFleets              []InstanceFleetConfig      `json:"InstanceFleets"`
	UnhealthyNodeReplacement    *bool                      `json:"UnhealthyNodeReplacement"`

	Ec2SubnetIDs                   []string       `json:"Ec2SubnetIds"`
	Placement                      *PlacementType `json:"Placement"`
	EmrManagedMasterSecurityGroup  *string        `json:"EmrManagedMasterSecurityGroup"`
	EmrManagedSlaveSecurityGroup   *string        `json:"EmrManagedSlaveSecurityGroup"`
	ServiceAccessSecurityGroup     *string        `json:"ServiceAccessSecurityGroup"`
	AdditionalMasterSecurityGroups []string       `json:"AdditionalMasterSecurityGroups"`
	AdditionalSlaveSecurityGroups  []string       `json:"AdditionalSlaveSecurityGroups"`
}

// PlacementType models PlacementType.
type PlacementType struct {
	AvailabilityZone  *string  `json:"AvailabilityZone"`
	AvailabilityZones []string `json:"AvailabilityZones"`
}

// InstanceGroupConfigInput models
// InstanceGroupConfig.
type InstanceGroupConfigInput struct {
	Name          *string `json:"Name"`
	InstanceRole  string  `json:"InstanceRole"`
	InstanceType  *string `json:"InstanceType"`
	InstanceCount *int32  `json:"InstanceCount"`
	Market        string  `json:"Market"`
	BidPrice      *string `json:"BidPrice"`

	CustomAmiID       *string            `json:"CustomAmiId"`
	Configurations    []Configuration    `json:"Configurations"`
	EbsConfiguration  *EbsConfiguration  `json:"EbsConfiguration"`
	AutoScalingPolicy *AutoScalingPolicy `json:"AutoScalingPolicy"`
}

// BootstrapActionConfigInput models BootstrapActionConfig.
type BootstrapActionConfigInput struct {
	Name                  *string                           `json:"Name"`
	ScriptBootstrapAction *ScriptBootstrapActionConfigInput `json:"ScriptBootstrapAction"`
}

// ScriptBootstrapActionConfigInput models ScriptBootstrapActionConfig.
type ScriptBootstrapActionConfigInput struct {
	Path *string  `json:"Path"`
	Args []string `json:"Args"`
}

// ApplicationInput models Application on the request path.
type ApplicationInput struct {
	Name    *string  `json:"Name"`
	Version *string  `json:"Version"`
	Args    []string `json:"Args"`
}

// TagInput models Tag on the request path.
type TagInput struct {
	Key   *string `json:"Key"`
	Value *string `json:"Value"`
}

// StepConfig models StepConfig.
type StepConfig struct {
	Name            *string              `json:"Name"`
	ActionOnFailure string               `json:"ActionOnFailure"`
	HadoopJarStep   *HadoopJarStepConfig `json:"HadoopJarStep"`
	// ExecutionRoleArn comes from the enclosing request, not from the StepConfig.
	ExecutionRoleArn string `json:"-"`
}

// HadoopJarStepConfig models HadoopJarStepConfig.
type HadoopJarStepConfig struct {
	Jar        *string        `json:"Jar"`
	MainClass  *string        `json:"MainClass"`
	Args       []string       `json:"Args"`
	Properties []KeyValueWire `json:"Properties"`
}

// KeyValueWire models KeyValue.
type KeyValueWire struct {
	Key   *string `json:"Key"`
	Value *string `json:"Value"`
}

// InstanceGroupModifyInput models
// InstanceGroupModifyConfig. Nil Configurations leave the group's
// configurations alone; an empty list deletes them.
type InstanceGroupModifyInput struct {
	InstanceGroupID *string `json:"InstanceGroupId"`
	InstanceCount   *int32  `json:"InstanceCount"`

	Configurations      []Configuration `json:"Configurations"`
	ReconfigurationType string          `json:"ReconfigurationType"` // MERGE or OVERWRITE (the default)
}

// AutoTerminationPolicy models AutoTerminationPolicy.
type AutoTerminationPolicy struct {
	IdleTimeout *int64 `json:"IdleTimeout,omitempty"`
}

// ClusterFilter carries the ListClusters state/creation-window predicate.
type ClusterFilter struct {
	States        map[string]bool
	CreatedAfter  *time.Time
	CreatedBefore *time.Time
}

// StepFilter carries the ListSteps state/id predicate.
type StepFilter struct {
	States map[string]bool
	IDs    map[string]bool
}

// InstanceFilter carries the ListInstances group/fleet/state predicate.
type InstanceFilter struct {
	GroupID    string
	FleetID    string
	FleetType  string
	GroupTypes map[string]bool
	States     map[string]bool
}

// HasGroup reports whether the filter selects by instance group.
func (f *InstanceFilter) HasGroup() bool { return f.GroupID != "" || len(f.GroupTypes) > 0 }

// HasFleet reports whether the filter selects by instance fleet.
func (f *InstanceFilter) HasFleet() bool { return f.FleetID != "" || f.FleetType != "" }

// CancelStepsInfo models CancelStepsInfo.
type CancelStepsInfo struct {
	StepID string `json:"StepId"`
	Status string `json:"Status"`
	Reason string `json:"Reason,omitempty"`
}

// SecurityConfigurationSummary models SecurityConfigurationSummary.
type SecurityConfigurationSummary struct {
	Name    string `json:"Name"`
	Created time.Time
}
