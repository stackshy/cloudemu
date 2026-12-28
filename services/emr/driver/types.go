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

// Step is a cluster step (a submitted job). Steps execute instantly, so their
// creation/start/end timeline collapses to the submission instant.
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
	Instances    []*Instance
	// Configurations are the group's own application configurations.
	// ConfigurationsVersion counts its reconfigurations.
	Configurations        []Configuration
	ConfigurationsVersion int64
}

// Instance is one EC2 node belonging to an instance group.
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
	Configurations           []Configuration              `json:"Configurations"`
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

	Configurations []Configuration `json:"Configurations"`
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
	InstanceGroupID     *string         `json:"InstanceGroupId"`
	InstanceCount       *int32          `json:"InstanceCount"`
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

// InstanceFilter carries the ListInstances group/state predicate.
type InstanceFilter struct {
	GroupID    string
	GroupTypes map[string]bool
	States     map[string]bool
}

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
