// Package driver defines the EMR cluster and step backend contract.
package driver

import "time"

// EMR manages EMR control-plane state.
type EMR interface {
	RunJobFlow(in *RunJobFlowInput) (*Cluster, error)
	AddSteps(clusterID string, steps []StepConfig) ([]string, error)
	CancelSteps(clusterID string, stepIDs []string) ([]CancelStepsInfo, error)
	Terminate(ids []string) error
	DescribeCluster(id string) (*Cluster, error)
	ListClusters(f ClusterFilter) []*Cluster
	ListSteps(clusterID string, f StepFilter) ([]*Step, error)
	DescribeStep(clusterID, stepID string) (*Step, error)
	SetClusterFlag(ids []string, flags ClusterFlags) error
	AddInstanceGroups(
		clusterID string, groups []InstanceGroupConfigInput,
	) (*Cluster, []string, error)
	ModifyInstanceGroups(configs []InstanceGroupModifyInput) error
	ListInstanceGroups(clusterID string) ([]*InstanceGroup, error)
	ListInstances(clusterID string, f InstanceFilter) ([]*Instance, error)
	ListBootstrapActions(clusterID string) ([]BootstrapAction, error)
	CreateSecurityConfig(name, config string) (time.Time, error)
	DescribeSecurityConfig(name string) (*SecurityConfig, error)
	DeleteSecurityConfig(name string) error
	ListSecurityConfigs() []SecurityConfigurationSummary
	AddTags(clusterID string, tags []TagInput) error
	RemoveTags(clusterID string, keys []string) error
	SetAutoTermination(clusterID string, p *AutoTerminationPolicy) error
	GetAutoTermination(clusterID string) (AutoTerminationPolicy, error)
}

// ClusterFlags updates only the supplied lifecycle flags.
type ClusterFlags struct {
	TerminationProtected, VisibleToAll, KeepAlive, UnhealthyNodeReplacement *bool
}

// ValidationError maps to the EMR ValidationException.
type ValidationError struct{ Message string }

// Error returns the validation failure message.
func (e *ValidationError) Error() string { return e.Message }
