// Package driver defines the EMR cluster and step backend contract.
package driver

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// EMR manages EMR control-plane state.
//
//cloudemu:primary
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
