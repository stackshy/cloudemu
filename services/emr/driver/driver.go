// Package driver defines the EMR cluster and step backend contract.
package driver

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// EMR manages EMR control-plane state.
type EMR interface {
	RunJobFlow(in *RunJobFlowInput) (*Cluster, error)
	DescribeCluster(id string) (*Cluster, error)
	ListClusters(f ClusterFilter) []*Cluster
	TerminateJobFlows(ids []string) error
	AddJobFlowSteps(clusterID string, steps []StepConfig) ([]string, error)
	ListSteps(clusterID string, f StepFilter) ([]*Step, error)
	DescribeStep(clusterID, stepID string) (*Step, error)
	CancelSteps(clusterID string, stepIDs []string) ([]CancelStepsInfo, error)
	AddInstanceGroups(
		clusterID string, groups []InstanceGroupConfigInput,
	) (*Cluster, []string, error)
	ModifyInstanceGroups(configs []InstanceGroupModifyInput) error
	ListInstanceGroups(clusterID string) ([]*InstanceGroup, error)
	AddInstanceFleet(clusterID string, fleet *InstanceFleetConfig) (*Cluster, string, error)
	ModifyInstanceFleet(clusterID string, fleet *InstanceFleetModifyConfig) error
	ListInstanceFleets(clusterID string) ([]*InstanceFleet, error)
	ModifyCluster(clusterID string, in ModifyClusterInput) (*Cluster, error)
	PutManagedScalingPolicy(clusterID string, p *ManagedScalingPolicy) error
	GetManagedScalingPolicy(clusterID string) (*ManagedScalingPolicy, error)
	RemoveManagedScalingPolicy(clusterID string) error
	PutAutoScalingPolicy(clusterID, groupID string, p *AutoScalingPolicy) (*Cluster, *InstanceGroup, error)
	RemoveAutoScalingPolicy(clusterID, groupID string) error
	ListInstances(clusterID string, f InstanceFilter) ([]*Instance, error)
	ListBootstrapActions(clusterID string) ([]BootstrapAction, error)
	SetTerminationProtection(ids []string, protected bool) error
	SetVisibleToAllUsers(ids []string, visible bool) error
	SetKeepJobFlowAliveWhenNoSteps(ids []string, keepAlive bool) error
	SetUnhealthyNodeReplacement(ids []string, replace bool) error
	AddTags(clusterID string, tags []TagInput) error
	RemoveTags(clusterID string, keys []string) error
	GetAutoTerminationPolicy(clusterID string) (AutoTerminationPolicy, error)
	PutAutoTerminationPolicy(clusterID string, p *AutoTerminationPolicy) error
	RemoveAutoTerminationPolicy(clusterID string) error
	CreateSecurityConfiguration(name, config string) (time.Time, error)
	DescribeSecurityConfiguration(name string) (*SecurityConfig, error)
	DeleteSecurityConfiguration(name string) error
	ListSecurityConfigurations() []SecurityConfigurationSummary
	GetBlockPublicAccessConfiguration() *BlockPublicAccess
	PutBlockPublicAccessConfiguration(cfg *BlockPublicAccessConfiguration) error
	ListReleaseLabels(f ReleaseLabelFilter) []string
	ListSupportedInstanceTypes(releaseLabel string) ([]SupportedInstanceType, error)
	CreateStudio(in *CreateStudioInput) (*Studio, error)
	DescribeStudio(id string) (*Studio, error)
	UpdateStudio(in *UpdateStudioInput) error
	DeleteStudio(id string) error
	ListStudios() []*Studio
	CreateStudioSessionMapping(in *StudioSessionMappingInput) error
	GetStudioSessionMapping(in *StudioSessionMappingInput) (*StudioSessionMapping, error)
	UpdateStudioSessionMapping(in *StudioSessionMappingInput) error
	DeleteStudioSessionMapping(in *StudioSessionMappingInput) error
	ListStudioSessionMappings(studioID, identityType string) ([]*StudioSessionMapping, error)
	StartNotebookExecution(in *StartNotebookExecutionInput) (*NotebookExecution, error)
	DescribeNotebookExecution(id string) (*NotebookExecution, error)
	StopNotebookExecution(id string) error
	ListNotebookExecutions(f NotebookExecutionFilter) []*NotebookExecution
}

// ValidationError maps to the EMR ValidationException on the wire while
// unwrapping to cerrors.InvalidArgument for Go callers.
type ValidationError struct{ Message string }

// Error returns the validation failure message.
func (e *ValidationError) Error() string { return e.Message }

// Unwrap returns a cerrors.InvalidArgument error so cerrors.IsInvalidArgument
// matches EMR validation failures.
func (e *ValidationError) Unwrap() error {
	if e == nil {
		return nil
	}

	return cerrors.New(cerrors.InvalidArgument, e.Message)
}
