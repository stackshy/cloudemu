package driver

import "context"

// Instance pool state values.
const (
	PoolActive  = "ACTIVE"
	PoolStopped = "STOPPED"
	PoolDeleted = "DELETED"
)

// Cluster state values.
const (
	ClusterPending    = "PENDING"
	ClusterRunning    = "RUNNING"
	ClusterTerminated = "TERMINATED"
)

// ClusterSourceAPI is the cluster_source reported for clusters created through
// the API surface (the only path the in-memory backend offers).
const ClusterSourceAPI = "API"

// InstancePoolConfig describes an instance pool to create or edit.
type InstancePoolConfig struct {
	Name                               string
	NodeTypeID                         string
	MinIdleInstances                   int32
	MaxCapacity                        int32
	IdleInstanceAutoterminationMinutes int32
	CustomTags                         map[string]string
}

// InstancePool describes an instance pool.
type InstancePool struct {
	ID                                 string
	Name                               string
	NodeTypeID                         string
	State                              string
	MinIdleInstances                   int32
	MaxCapacity                        int32
	IdleInstanceAutoterminationMinutes int32
	CustomTags                         map[string]string
}

// ClusterConfig describes a cluster to create or edit.
type ClusterConfig struct {
	Name              string
	SparkVersion      string
	NodeTypeID        string
	NumWorkers        int32
	AutoscaleMin      int32
	AutoscaleMax      int32
	RuntimeEngine     string
	CustomTags        map[string]string
	PolicyID          string
	InstancePoolID    string
	AzureAvailability string
	// AutoterminationMinutes is the idle time after which the cluster stops;
	// 0 means never.
	AutoterminationMinutes int32
}

// Cluster describes a compute cluster.
type Cluster struct {
	ID                string
	Name              string
	SparkVersion      string
	NodeTypeID        string
	State             string
	NumWorkers        int32
	AutoscaleMin      int32
	AutoscaleMax      int32
	RuntimeEngine     string
	CustomTags        map[string]string
	PolicyID          string
	InstancePoolID    string
	AzureAvailability string
	// ClusterSource is assigned by the backend, not the caller. Real Databricks
	// reports how the cluster was created (API / UI / JOB); the in-memory
	// backend always creates via the API surface, so it reports "API".
	ClusterSource string
	Pinned        bool
	// AutoterminationMinutes is as in ClusterConfig.
	AutoterminationMinutes int32
}

// NodeType describes an available compute node type.
type NodeType struct {
	NodeTypeID  string
	Description string
	NumCores    float64
	MemoryMB    int32
}

// SparkVersion describes an available runtime version.
type SparkVersion struct {
	Key  string
	Name string
}

// JobConfig describes a job to create or update. SettingsJSON is the raw job
// settings object (name, tasks, …) echoed back on Get.
type JobConfig struct {
	Name         string
	SettingsJSON []byte
}

// Job describes a job.
type Job struct {
	ID              int64
	Name            string
	CreatorUserName string
	CreatedTime     int64
	SettingsJSON    []byte
}

// AccessControl is a single access-control entry. Exactly one principal field
// is set.
type AccessControl struct {
	UserName             string
	GroupName            string
	ServicePrincipalName string
	PermissionLevel      string
}

// ObjectPermissions is the permission set on a securable object.
type ObjectPermissions struct {
	ObjectID          string
	ObjectType        string
	AccessControlList []AccessControl
}

// Run life-cycle and result state values.
const (
	RunRunning     = "RUNNING"
	RunTerminated  = "TERMINATED"
	ResultSuccess  = "SUCCESS"
	ResultCanceled = "CANCELED"
)

// Library install status values.
const (
	LibraryInstalled          = "INSTALLED"
	LibraryUninstallOnRestart = "UNINSTALL_ON_RESTART"
)

// Run describes a single job run.
type Run struct {
	RunID          int64
	JobID          int64
	RunName        string
	LifeCycleState string
	ResultState    string
	StateMessage   string
	StartTime      int64
	EndTime        int64
}

// RunOutput is the output of a completed run.
type RunOutput struct {
	Run            Run
	NotebookResult string
}

// ClusterPolicyConfig describes a cluster policy to create or edit.
type ClusterPolicyConfig struct {
	Name               string
	Definition         string
	Description        string
	MaxClustersPerUser int64
}

// ClusterPolicy describes a cluster policy.
type ClusterPolicy struct {
	PolicyID           string
	Name               string
	Definition         string
	Description        string
	MaxClustersPerUser int64
	CreatorUserName    string
	CreatedAt          int64
}

// LibrarySpec identifies a library to install on a cluster. Exactly one source
// field is typically set.
type LibrarySpec struct {
	Jar              string
	Egg              string
	Whl              string
	PypiPackage      string
	MavenCoordinates string
	Cran             string
}

// LibraryStatus is the install status of a library on a cluster.
type LibraryStatus struct {
	Library LibrarySpec
	Status  string
}

// ClusterLibraryStatuses bundles a cluster's library statuses.
type ClusterLibraryStatuses struct {
	ClusterID string
	Statuses  []LibraryStatus
}

// DataPlane is the interface for the Databricks workspace data plane: compute
// (instance pools, clusters, cluster policies, libraries), jobs and runs, and
// object permissions. It is separate from the ARM-level Databricks (workspace
// management) interface.
//
// workspaceID is Workspace.WorkspaceID of the workspace that owns the data. The
// empty string is the default workspace, which exists without an ARM resource
// and has no entry in ListWorkspaces. An id no workspace has is NotFound.
//
//cloudemu:primary
type DataPlane interface {
	CreateInstancePool(ctx context.Context, workspaceID string, cfg InstancePoolConfig) (*InstancePool, error)
	GetInstancePool(ctx context.Context, workspaceID, id string) (*InstancePool, error)
	ListInstancePools(ctx context.Context, workspaceID string) ([]InstancePool, error)
	EditInstancePool(ctx context.Context, workspaceID, id string, cfg InstancePoolConfig) error
	DeleteInstancePool(ctx context.Context, workspaceID, id string) error

	CreateCluster(ctx context.Context, workspaceID string, cfg ClusterConfig) (*Cluster, error)
	GetCluster(ctx context.Context, workspaceID, id string) (*Cluster, error)
	ListClusters(ctx context.Context, workspaceID string) ([]Cluster, error)
	EditCluster(ctx context.Context, workspaceID, id string, cfg ClusterConfig) error
	DeleteCluster(ctx context.Context, workspaceID, id string) error
	PermanentDeleteCluster(ctx context.Context, workspaceID, id string) error
	StartCluster(ctx context.Context, workspaceID, id string) error
	RestartCluster(ctx context.Context, workspaceID, id string) error
	ResizeCluster(ctx context.Context, workspaceID, id string, numWorkers, autoscaleMin, autoscaleMax int32) error
	PinCluster(ctx context.Context, workspaceID, id string) error
	UnpinCluster(ctx context.Context, workspaceID, id string) error
	ListNodeTypes(ctx context.Context, workspaceID string) ([]NodeType, error)
	ListSparkVersions(ctx context.Context, workspaceID string) ([]SparkVersion, error)
	ListZones(ctx context.Context, workspaceID string) (zones []string, defaultZone string, err error)

	CreateJob(ctx context.Context, workspaceID string, cfg JobConfig) (int64, error)
	GetJob(ctx context.Context, workspaceID string, id int64) (*Job, error)
	ListJobs(ctx context.Context, workspaceID string) ([]Job, error)
	UpdateJob(ctx context.Context, workspaceID string, id int64, cfg JobConfig) error
	ResetJob(ctx context.Context, workspaceID string, id int64, cfg JobConfig) error
	DeleteJob(ctx context.Context, workspaceID string, id int64) error
	RunJobNow(ctx context.Context, workspaceID string, id int64) (int64, error)

	SubmitRun(ctx context.Context, workspaceID, runName string) (int64, error)
	GetRun(ctx context.Context, workspaceID string, runID int64) (*Run, error)
	ListRuns(ctx context.Context, workspaceID string, jobID int64) ([]Run, error)
	CancelRun(ctx context.Context, workspaceID string, runID int64) error
	CancelAllRuns(ctx context.Context, workspaceID string, jobID int64) error
	DeleteRun(ctx context.Context, workspaceID string, runID int64) error
	RepairRun(ctx context.Context, workspaceID string, runID int64) (int64, error)
	GetRunOutput(ctx context.Context, workspaceID string, runID int64) (*RunOutput, error)

	CreateClusterPolicy(ctx context.Context, workspaceID string, cfg ClusterPolicyConfig) (*ClusterPolicy, error)
	GetClusterPolicy(ctx context.Context, workspaceID, policyID string) (*ClusterPolicy, error)
	EditClusterPolicy(ctx context.Context, workspaceID, policyID string, cfg ClusterPolicyConfig) error
	DeleteClusterPolicy(ctx context.Context, workspaceID, policyID string) error
	ListClusterPolicies(ctx context.Context, workspaceID string) ([]ClusterPolicy, error)

	InstallLibraries(ctx context.Context, workspaceID, clusterID string, libs []LibrarySpec) error
	UninstallLibraries(ctx context.Context, workspaceID, clusterID string, libs []LibrarySpec) error
	ClusterLibraryStatuses(ctx context.Context, workspaceID, clusterID string) ([]LibraryStatus, error)
	AllClusterLibraryStatuses(ctx context.Context, workspaceID string) ([]ClusterLibraryStatuses, error)

	GetPermissions(ctx context.Context, workspaceID, objectType, objectID string) (*ObjectPermissions, error)
	SetPermissions(ctx context.Context, workspaceID, objectType, objectID string, acl []AccessControl) (*ObjectPermissions, error)
	UpdatePermissions(ctx context.Context, workspaceID, objectType, objectID string, acl []AccessControl) (*ObjectPermissions, error)
}
