// Package driver defines the EMR cluster and step backend contract.
package driver

import (
	"context"
	"time"
)

// ExValidation is the reason of a request EMR refuses with ValidationException;
// its other client errors are InvalidRequestException.
const ExValidation = "ValidationException"

// EMR manages EMR control-plane state.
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
}
