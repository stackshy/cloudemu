// Package driver defines the EMR cluster and step backend contract.
package driver

import (
	"context"
	"time"
)

// ExValidation is the reason of a request EMR refuses with ValidationException;
// its other client errors are InvalidRequestException.
const ExValidation = "ValidationException"

// EMR manages EMR control-plane state. A list that takes a marker returns one
// page and the marker of the next, empty on the last; see ListPager.
//
//cloudemu:primary
type EMR interface {
	RunJobFlow(ctx context.Context, in *RunJobFlowInput) (*Cluster, error)
	DescribeCluster(ctx context.Context, id string) (*Cluster, error)
	ListClusters(ctx context.Context, f ClusterFilter) ([]*Cluster, error)
	TerminateJobFlows(ctx context.Context, ids []string) error
	AddJobFlowSteps(ctx context.Context, clusterID string, steps []StepConfig) ([]string, error)
	ListSteps(ctx context.Context, clusterID string, f StepFilter) ([]*Step, error)
	DescribeStep(ctx context.Context, clusterID, stepID string) (*Step, error)
	CancelSteps(ctx context.Context, clusterID string, stepIDs []string) ([]CancelStepsInfo, error)
	AddInstanceGroups(
		ctx context.Context, clusterID string, groups []InstanceGroupConfigInput,
	) (*Cluster, []string, error)
	ModifyInstanceGroups(ctx context.Context, configs []InstanceGroupModifyInput) error
	ListInstanceGroups(ctx context.Context, clusterID string) ([]*InstanceGroup, error)
	AddInstanceFleet(ctx context.Context, clusterID string, fleet *InstanceFleetConfig) (*Cluster, string, error)
	ModifyInstanceFleet(ctx context.Context, clusterID string, fleet *InstanceFleetModifyConfig) error
	ListInstanceFleets(ctx context.Context, clusterID, marker string) ([]*InstanceFleet, string, error)
	ModifyCluster(ctx context.Context, clusterID string, in ModifyClusterInput) (*Cluster, error)
	PutManagedScalingPolicy(ctx context.Context, clusterID string, p *ManagedScalingPolicy) error
	GetManagedScalingPolicy(ctx context.Context, clusterID string) (*ManagedScalingPolicy, error)
	RemoveManagedScalingPolicy(ctx context.Context, clusterID string) error
	PutAutoScalingPolicy(ctx context.Context, clusterID, groupID string, p *AutoScalingPolicy) (*Cluster, *InstanceGroup, error)
	RemoveAutoScalingPolicy(ctx context.Context, clusterID, groupID string) error
	ListInstances(ctx context.Context, clusterID string, f InstanceFilter) ([]*Instance, error)
	ListBootstrapActions(ctx context.Context, clusterID string) ([]BootstrapAction, error)
	SetTerminationProtection(ctx context.Context, ids []string, protected bool) error
	SetVisibleToAllUsers(ctx context.Context, ids []string, visible bool) error
	SetKeepJobFlowAliveWhenNoSteps(ctx context.Context, ids []string, keepAlive bool) error
	SetUnhealthyNodeReplacement(ctx context.Context, ids []string, replace bool) error
	AddTags(ctx context.Context, clusterID string, tags []TagInput) error
	RemoveTags(ctx context.Context, clusterID string, keys []string) error
	GetAutoTerminationPolicy(ctx context.Context, clusterID string) (AutoTerminationPolicy, error)
	PutAutoTerminationPolicy(ctx context.Context, clusterID string, p *AutoTerminationPolicy) error
	RemoveAutoTerminationPolicy(ctx context.Context, clusterID string) error
	CreateSecurityConfiguration(ctx context.Context, name, config string) (time.Time, error)
	DescribeSecurityConfiguration(ctx context.Context, name string) (*SecurityConfig, error)
	DeleteSecurityConfiguration(ctx context.Context, name string) error
	ListSecurityConfigurations(ctx context.Context) ([]SecurityConfigurationSummary, error)
	GetBlockPublicAccessConfiguration(ctx context.Context) (*BlockPublicAccess, error)
	PutBlockPublicAccessConfiguration(ctx context.Context, cfg *BlockPublicAccessConfiguration) error
	ListReleaseLabels(ctx context.Context, f ReleaseLabelFilter) ([]string, string, error)
	ListSupportedInstanceTypes(ctx context.Context, releaseLabel, marker string) ([]SupportedInstanceType, string, error)
	CreateStudio(ctx context.Context, in *CreateStudioInput) (*Studio, error)
	DescribeStudio(ctx context.Context, id string) (*Studio, error)
	UpdateStudio(ctx context.Context, in *UpdateStudioInput) error
	DeleteStudio(ctx context.Context, id string) error
	ListStudios(ctx context.Context, marker string) ([]*Studio, string, error)
	CreateStudioSessionMapping(ctx context.Context, in *StudioSessionMappingInput) error
	GetStudioSessionMapping(ctx context.Context, in *StudioSessionMappingInput) (*StudioSessionMapping, error)
	UpdateStudioSessionMapping(ctx context.Context, in *StudioSessionMappingInput) error
	DeleteStudioSessionMapping(ctx context.Context, in *StudioSessionMappingInput) error
	ListStudioSessionMappings(ctx context.Context, f StudioSessionMappingFilter) ([]*StudioSessionMapping, string, error)
	StartNotebookExecution(ctx context.Context, in *StartNotebookExecutionInput) (*NotebookExecution, error)
	DescribeNotebookExecution(ctx context.Context, id string) (*NotebookExecution, error)
	StopNotebookExecution(ctx context.Context, id string) error
	ListNotebookExecutions(ctx context.Context, f NotebookExecutionFilter, marker string) ([]*NotebookExecution, string, error)
}
