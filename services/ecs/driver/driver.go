// Package driver defines the interface and plain-Go types for Amazon ECS
// (Elastic Container Service) mock implementations. It is deliberately free of
// wire concerns: the server package maps these types to the AWS JSON 1.1 shape.
package driver

import (
	"context"
	"encoding/json"
)

// Tag is a resource tag key/value pair.
type Tag struct {
	Key   string
	Value string
}

// Setting is a cluster setting (name/value), e.g. containerInsights.
type Setting struct {
	Name  string
	Value string
}

// Cluster is an ECS cluster. Configuration is stored and echoed verbatim as raw
// JSON (execute-command/managed-storage passthrough). CapacityProviders and
// DefaultCapacityProviderStrategy are set by PutClusterCapacityProviders and
// echoed but not resolved to real capacity-provider resources.
type Cluster struct {
	ARN                               string
	Name                              string
	Status                            string
	RegisteredContainerInstancesCount int
	RunningTasksCount                 int
	PendingTasksCount                 int
	ActiveServicesCount               int
	Tags                              []Tag
	Settings                          []Setting
	Configuration                     json.RawMessage `json:",omitempty"`
	CapacityProviders                 []string
	DefaultCapacityProviderStrategy   []CapacityProviderStrategyItem
}

// Attribute is a name/value attribute attached to a resource (typically a
// container instance). TargetID identifies the resource and TargetType is the
// kind of target (e.g. container-instance).
type Attribute struct {
	Name       string
	Value      string
	TargetID   string
	TargetType string
}

// AccountSetting is an ECS account setting (name/value), e.g.
// containerInsights or serviceLongArnFormat.
type AccountSetting struct {
	Name  string
	Value string
}

// Resource is a container-instance resource advertisement (CPU, MEMORY, PORTS,
// …). Only the value carried by the resource's declared Type is meaningful.
type Resource struct {
	Name           string
	Type           string
	IntegerValue   int
	DoubleValue    float64
	LongValue      int64
	StringSetValue []string
}

// Session is a synthetic ExecuteCommand SSM session.
type Session struct {
	SessionID  string
	StreamURL  string
	TokenValue string
}

// KeyValue is an environment variable entry (name/value).
type KeyValue struct {
	Name  string
	Value string
}

// PortMapping maps a container port to a host port.
type PortMapping struct {
	ContainerPort int
	HostPort      int
	Protocol      string
	Name          string
	AppProtocol   string
}

// Secret is a secret injected into a container: Name is the environment
// variable and ValueFrom is the ARN of the Secrets Manager secret or SSM
// parameter it is sourced from.
type Secret struct {
	Name      string
	ValueFrom string
}

// EnvironmentFile references an env-var file (an S3 object) whose contents are
// loaded into the container environment. Type is typically "s3".
type EnvironmentFile struct {
	Value string
	Type  string
}

// HealthCheck is a container health check command and its timing parameters
// (all durations in seconds).
type HealthCheck struct {
	Command     []string
	Interval    int
	Timeout     int
	Retries     int
	StartPeriod int
}

// ContainerDependency expresses a start/stop ordering dependency on another
// container in the same task (Condition: START|COMPLETE|SUCCESS|HEALTHY).
type ContainerDependency struct {
	ContainerName string
	Condition     string
}

// MountPoint mounts a task-level volume into a container filesystem.
type MountPoint struct {
	SourceVolume  string
	ContainerPath string
	ReadOnly      bool
}

// VolumeFrom mounts all volumes from another container in the same task.
type VolumeFrom struct {
	SourceContainer string
	ReadOnly        bool
}

// LogConfiguration is a container's log driver configuration.
type LogConfiguration struct {
	LogDriver     string
	Options       map[string]string
	SecretOptions []Secret
}

// Ulimit is a container ulimit setting (units depend on Name).
type Ulimit struct {
	Name      string
	SoftLimit int
	HardLimit int
}

// ResourceRequirement declares a GPU or InferenceAccelerator resource the
// container needs (Type: GPU|InferenceAccelerator).
type ResourceRequirement struct {
	Value string
	Type  string
}

// ContainerDefinition describes a single container within a task definition.
// LinuxParameters and FirelensConfiguration are stored and echoed verbatim as
// raw JSON (passthrough), preserving fidelity without modeling every sub-field.
type ContainerDefinition struct {
	Name                   string
	Image                  string
	CPU                    int
	Memory                 int
	MemoryReservation      int
	Essential              bool
	PortMappings           []PortMapping
	Command                []string
	EntryPoint             []string
	Environment            []KeyValue
	Secrets                []Secret
	EnvironmentFiles       []EnvironmentFile
	HealthCheck            *HealthCheck
	DependsOn              []ContainerDependency
	MountPoints            []MountPoint
	VolumesFrom            []VolumeFrom
	LogConfiguration       *LogConfiguration
	Ulimits                []Ulimit
	ResourceRequirements   []ResourceRequirement
	LinuxParameters        json.RawMessage `json:",omitempty"`
	FirelensConfiguration  json.RawMessage `json:",omitempty"`
	StopTimeout            int
	StartTimeout           int
	User                   string
	WorkingDirectory       string
	Hostname               string
	Privileged             bool
	ReadonlyRootFilesystem bool
}

// HostVolumeProperties is the host-path backing of a bind-mount volume.
type HostVolumeProperties struct {
	SourcePath string
}

// Volume is a task-level volume. EFSVolumeConfiguration and
// DockerVolumeConfiguration are stored and echoed verbatim as raw JSON.
type Volume struct {
	Name                      string
	Host                      *HostVolumeProperties
	EFSVolumeConfiguration    json.RawMessage `json:",omitempty"`
	DockerVolumeConfiguration json.RawMessage `json:",omitempty"`
}

// EphemeralStorage is the amount of ephemeral storage (in GiB) for a Fargate task.
type EphemeralStorage struct {
	SizeInGiB int
}

// RuntimePlatform pins the CPU architecture and operating-system family a task
// runs on.
type RuntimePlatform struct {
	CPUArchitecture       string
	OperatingSystemFamily string
}

// ProxyConfiguration configures an App Mesh proxy (Envoy) for the task.
type ProxyConfiguration struct {
	Type          string
	ContainerName string
	Properties    []KeyValue
}

// PlacementConstraint is a task-definition placement constraint
// (Type: memberOf|distinctInstance, with an optional cluster-query Expression).
type PlacementConstraint struct {
	Type       string
	Expression string
}

// InferenceAccelerator attaches an Elastic Inference accelerator device to the task.
type InferenceAccelerator struct {
	DeviceName string
	DeviceType string
}

// TaskDefinition is a registered ECS task definition revision.
type TaskDefinition struct {
	ARN                     string
	Family                  string
	Revision                int
	Status                  string
	ContainerDefinitions    []ContainerDefinition
	CPU                     string
	Memory                  string
	NetworkMode             string
	RequiresCompatibilities []string
	TaskRoleARN             string
	ExecutionRoleARN        string
	Volumes                 []Volume
	EphemeralStorage        *EphemeralStorage
	PidMode                 string
	IpcMode                 string
	RuntimePlatform         *RuntimePlatform
	ProxyConfiguration      *ProxyConfiguration
	PlacementConstraints    []PlacementConstraint
	InferenceAccelerators   []InferenceAccelerator
	EnableFaultInjection    bool
	RegisteredBy            string
	RegisteredAt            string
	DeregisteredAt          string
	Tags                    []Tag
}

// NetworkBinding is a container port mapping resolved at task launch: the
// host IP/port bound to a container port. It is populated only for bridge and
// host network mode; an awsvpc/Fargate task carries no port bindings since
// traffic reaches the container directly through its ENI address.
type NetworkBinding struct {
	BindIP        string
	ContainerPort int
	HostPort      int
	Protocol      string
}

// Container is a running container within a task. ExitCode, Reason, and
// RuntimeID are populated only when the task is backed by a real
// config.ContainerEngine; they stay zero for the default synthetic tasks.
type Container struct {
	// ARN is the container's own ARN
	// (arn:aws:ecs:<region>:<account>:container/<cluster>/<task-id>/<id>).
	ARN             string
	Name            string
	Image           string
	LastStatus      string
	ExitCode        int
	Reason          string
	RuntimeID       string
	NetworkBindings []NetworkBinding
	// NetworkInterfaces lists the task ENI addresses of an awsvpc container. Its
	// AttachmentID equals the ID of the task's ElasticNetworkInterface attachment.
	NetworkInterfaces []ContainerNetworkInterface
	// ManagedAgents lists the agents ECS manages in the container. A task started
	// with enableExecuteCommand reports the ExecuteCommandAgent here.
	ManagedAgents []ManagedAgent
}

// ContainerNetworkInterface is one awsvpc network interface of a container.
type ContainerNetworkInterface struct {
	AttachmentID       string
	PrivateIPv4Address string
	IPv6Address        string
}

// ManagedAgent is an agent ECS runs inside a container (for example the
// ExecuteCommandAgent). LastStartedAt is an RFC3339 instant.
type ManagedAgent struct {
	Name          string
	LastStatus    string
	LastStartedAt string
	Reason        string
}

// Attachment is a resource attached to a task, such as the elastic network
// interface an awsvpc/Fargate task is placed behind. Details carries the
// attachment-specific key/value pairs (e.g. networkInterfaceId, privateIPv4Address).
type Attachment struct {
	ID      string
	Type    string
	Status  string
	Details []KeyValue
}

// AwsVpcConfiguration is the awsvpc networking parameters supplied to RunTask
// (subnets, security groups, and public-IP assignment).
type AwsVpcConfiguration struct {
	Subnets        []string
	SecurityGroups []string
	AssignPublicIP string
}

// NetworkConfiguration wraps the awsvpc configuration for a task or service.
type NetworkConfiguration struct {
	AwsVpcConfiguration *AwsVpcConfiguration
}

// CapacityProviderStrategyItem is one entry of a capacity-provider strategy.
// It is decoded and accepted but not yet resolved to real capacity-provider
// resources (Wave 4).
type CapacityProviderStrategyItem struct {
	CapacityProvider string
	Base             int
	Weight           int
}

// ManagedScaling is the managed-scaling block of an Auto Scaling group
// capacity provider. Nil integer pointers mean "not set".
type ManagedScaling struct {
	Status                 string
	TargetCapacity         *int
	MinimumScalingStepSize *int
	MaximumScalingStepSize *int
	InstanceWarmupPeriod   *int
}

// AutoScalingGroupProvider is the Auto Scaling group backing an
// EC2_AUTOSCALING capacity provider. On update AutoScalingGroupARN is ignored
// (the group cannot be changed) and empty fields leave the stored value alone.
type AutoScalingGroupProvider struct {
	AutoScalingGroupARN          string
	ManagedScaling               *ManagedScaling
	ManagedTerminationProtection string
	ManagedDraining              string
}

// CapacityProvider is an ECS capacity provider. The predefined FARGATE and
// FARGATE_SPOT providers are reported with Type FARGATE / FARGATE_SPOT and
// cannot be tagged. ManagedInstancesProvider is stored and echoed verbatim as
// raw JSON; the emulator does not launch managed instances from it.
type CapacityProvider struct {
	ARN                      string
	Name                     string
	Status                   string
	Type                     string
	Cluster                  string
	UpdateStatus             string
	UpdateStatusReason       string
	AutoScalingGroupProvider *AutoScalingGroupProvider
	ManagedInstancesProvider json.RawMessage `json:",omitempty"`
	Tags                     []Tag
}

// CreateCapacityProviderInput describes a capacity provider to create. Exactly
// one of AutoScalingGroupProvider and ManagedInstancesProvider must be set.
type CreateCapacityProviderInput struct {
	Name                     string
	Cluster                  string
	AutoScalingGroupProvider *AutoScalingGroupProvider
	ManagedInstancesProvider json.RawMessage
	Tags                     []Tag
}

// UpdateCapacityProviderInput describes changes to an existing capacity
// provider. Nil blocks leave the stored configuration unchanged.
type UpdateCapacityProviderInput struct {
	Name                     string
	Cluster                  string
	AutoScalingGroupProvider *AutoScalingGroupProvider
	ManagedInstancesProvider json.RawMessage
}

// Task is a running or stopped ECS task.
type Task struct {
	ARN                  string
	ClusterARN           string
	TaskDefinitionARN    string
	ContainerInstanceARN string
	LastStatus           string
	DesiredStatus        string
	LaunchType           string
	PlatformVersion      string
	Group                string
	StartedBy            string
	CreatedAt            string
	// StartedAt, StoppingAt and StoppedAt are the RFC3339 instants the task
	// reached RUNNING, began stopping, and reached STOPPED (empty until then).
	StartedAt     string
	StoppingAt    string
	StoppedAt     string
	StoppedReason string
	StopCode      string
	// EnableExecuteCommand records whether the task was started with ECS Exec
	// enabled. It is fixed at launch and cannot be changed on a running task.
	EnableExecuteCommand bool
	// ProtectionEnabled and ProtectionExpiresAt (RFC3339) are the task's
	// scale-in protection, set by UpdateTaskProtection. Protection counts as
	// active only until ProtectionExpiresAt.
	ProtectionEnabled   bool
	ProtectionExpiresAt string
	// EventVersion counts the task state changes published so far for the task,
	// the detail.version of its last ECS Task State Change event.
	EventVersion int
	// CPU and Memory are the task-level size (from the task definition, empty
	// when it sets none).
	CPU    string
	Memory string
	// AvailabilityZone is the zone the task was placed in.
	AvailabilityZone string
	// Connectivity is CONNECTED once the task is running, empty before.
	Connectivity string
	Containers   []Container
	Attachments  []Attachment
	Tags         []Tag
}

// Deployment is one rolling-update deployment of a service. In the synchronous
// service model a service always has one PRIMARY deployment; a new
// taskDefinition/desiredCount/forceNewDeployment update creates a new PRIMARY
// and moves the previous one to ACTIVE (drained to zero tasks).
type Deployment struct {
	ID                 string
	Status             string // PRIMARY | ACTIVE
	TaskDefinition     string
	DesiredCount       int
	RunningCount       int
	PendingCount       int
	LaunchType         string
	RolloutState       string // COMPLETED | IN_PROGRESS | FAILED
	RolloutStateReason string
	CreatedAt          string
	UpdatedAt          string
	// ServiceConnect echoes the service's Service Connect configuration at the
	// time of the deployment.
	ServiceConnect *ServiceConnectConfiguration
}

// ServiceEvent is one entry of a service's event log.
type ServiceEvent struct {
	ID        string
	CreatedAt string
	Message   string
}

// LoadBalancer associates a service's container/port with an Elastic Load
// Balancing target group. The service scheduler registers each RUNNING task it
// places against TargetGroupARN (when a TargetRegistrar is wired) and
// deregisters it when the task stops or the service scales down; health-check
// evaluation itself is the target group's own concern.
type LoadBalancer struct {
	TargetGroupARN   string
	LoadBalancerName string
	ContainerName    string
	ContainerPort    int
}

// ServiceRegistry associates a service with a service-discovery registry (Cloud
// Map). Accepted and echoed but not wired to real registration.
type ServiceRegistry struct {
	RegistryARN   string
	ContainerName string
	ContainerPort int
	Port          int
}

// DeploymentCircuitBreaker configures the rolling-update circuit breaker. It is
// accepted and echoed but not simulated (no automatic rollback is performed).
type DeploymentCircuitBreaker struct {
	Enable   bool
	Rollback bool
}

// DeploymentConfiguration carries the rolling-update batch bounds and circuit
// breaker. The percentages are accepted and echoed but not used to stage the
// synchronous convergence.
type DeploymentConfiguration struct {
	MaximumPercent           *int
	MinimumHealthyPercent    *int
	DeploymentCircuitBreaker *DeploymentCircuitBreaker
}

// Service is an ECS service.
type Service struct {
	ARN                           string
	Name                          string
	ClusterARN                    string
	TaskDefinition                string
	RoleARN                       string
	CreatedBy                     string
	DesiredCount                  int
	RunningCount                  int
	PendingCount                  int
	Status                        string
	LaunchType                    string
	SchedulingStrategy            string
	DeploymentController          string // ECS | CODE_DEPLOY | EXTERNAL
	PlatformVersion               string
	PropagateTags                 string
	EnableExecuteCommand          bool
	HealthCheckGracePeriodSeconds *int
	CreatedAt                     string
	DeploymentConfiguration       *DeploymentConfiguration
	NetworkConfiguration          *NetworkConfiguration
	CapacityProviderStrategy      []CapacityProviderStrategyItem
	LoadBalancers                 []LoadBalancer
	ServiceRegistries             []ServiceRegistry
	Deployments                   []Deployment
	Events                        []ServiceEvent
	Tags                          []Tag
	// TaskSets is filled by DescribeServices for a service that uses the
	// EXTERNAL deployment controller; it is not stored on the service.
	TaskSets []TaskSet
	// ServiceConnect is the service's Service Connect configuration, if any.
	ServiceConnect *ServiceConnectConfiguration
	// AvailabilityZoneRebalancing is "ENABLED" or "DISABLED". Real ECS always
	// reports this field (defaulting new services to "DISABLED" when the
	// caller doesn't specify it), so it is never left empty on a stored
	// service.
	AvailabilityZoneRebalancing string
}

// ContainerInstance is an EC2 instance registered into a cluster. It models a
// real capacity pool: RegisteredCPU/RegisteredMemory are the total resources the
// instance advertised at registration; RemainingCPU/RemainingMemory are what is
// still free after placed tasks reserved their share. Units are ECS CPU units
// and MiB of memory.
type ContainerInstance struct {
	ARN               string
	EC2InstanceID     string
	Status            string
	RunningTasksCount int
	PendingTasksCount int
	AgentConnected    bool
	RegisteredCPU     int
	RegisteredMemory  int
	RemainingCPU      int
	RemainingMemory   int
	// Version counts the changes to the instance, the detail.version of its
	// last ECS Container Instance State Change event.
	Version int
	Tags    []Tag
}

// Failure describes a resource that could not be resolved in a batch
// Describe/RunTask call. Reason is typically "MISSING".
type Failure struct {
	ARN    string
	Reason string
	Detail string
}

// CreateClusterInput describes a cluster to create.
type CreateClusterInput struct {
	Name     string
	Tags     []Tag
	Settings []Setting
}

// RegisterTaskDefinitionInput describes a task definition revision to register.
type RegisterTaskDefinitionInput struct {
	Family                  string
	ContainerDefinitions    []ContainerDefinition
	CPU                     string
	Memory                  string
	NetworkMode             string
	RequiresCompatibilities []string
	TaskRoleARN             string
	ExecutionRoleARN        string
	Volumes                 []Volume
	EphemeralStorage        *EphemeralStorage
	PidMode                 string
	IpcMode                 string
	RuntimePlatform         *RuntimePlatform
	ProxyConfiguration      *ProxyConfiguration
	PlacementConstraints    []PlacementConstraint
	InferenceAccelerators   []InferenceAccelerator
	EnableFaultInjection    bool
	Tags                    []Tag
}

// RunTaskInput describes tasks to run. NetworkConfiguration is required for the
// FARGATE launch type (awsvpc). CapacityProviderStrategy is accepted but not yet
// resolved to real capacity-provider resources (Wave 4).
type RunTaskInput struct {
	TaskDefinition           string
	Cluster                  string
	Count                    int
	LaunchType               string
	PlatformVersion          string
	Group                    string
	StartedBy                string
	NetworkConfiguration     *NetworkConfiguration
	CapacityProviderStrategy []CapacityProviderStrategyItem
	EnableExecuteCommand     bool
	Tags                     []Tag
}

// CreateServiceInput describes a service to create. CapacityProviderStrategy is
// accepted but not yet resolved to real capacity-provider resources (Wave 4).
type CreateServiceInput struct {
	ServiceName                   string
	Cluster                       string
	TaskDefinition                string
	DesiredCount                  int
	LaunchType                    string
	Role                          string
	SchedulingStrategy            string
	DeploymentController          string
	PlatformVersion               string
	PropagateTags                 string
	EnableExecuteCommand          bool
	HealthCheckGracePeriodSeconds *int
	DeploymentConfiguration       *DeploymentConfiguration
	NetworkConfiguration          *NetworkConfiguration
	CapacityProviderStrategy      []CapacityProviderStrategyItem
	LoadBalancers                 []LoadBalancer
	ServiceRegistries             []ServiceRegistry
	ServiceConnect                *ServiceConnectConfiguration
	Tags                          []Tag
	// AvailabilityZoneRebalancing is "ENABLED" or "DISABLED"; an empty value
	// defaults to "DISABLED" (matching real ECS).
	AvailabilityZoneRebalancing string
}

// UpdateServiceInput describes mutations to an existing service. Nil pointers
// leave the corresponding field unchanged; only taskDefinition, desiredCount,
// and forceNewDeployment drive task reconciliation, the rest are stored/echoed.
type UpdateServiceInput struct {
	Service                       string
	Cluster                       string
	TaskDefinition                string
	DesiredCount                  *int
	ForceNewDeployment            bool
	PlatformVersion               string
	PropagateTags                 string
	EnableExecuteCommand          *bool
	HealthCheckGracePeriodSeconds *int
	DeploymentConfiguration       *DeploymentConfiguration
	NetworkConfiguration          *NetworkConfiguration
	CapacityProviderStrategy      []CapacityProviderStrategyItem
	LoadBalancers                 []LoadBalancer
	ServiceRegistries             []ServiceRegistry
	ServiceConnect                *ServiceConnectConfiguration
	// AvailabilityZoneRebalancing is "ENABLED" or "DISABLED"; an empty value
	// leaves the service's current setting unchanged.
	AvailabilityZoneRebalancing string
}

// RegisterContainerInstanceInput describes an EC2 container instance to register
// into a cluster's capacity pool. InstanceIdentityDocument, when present, is
// parsed for its instanceId to derive the EC2 instance id.
type RegisterContainerInstanceInput struct {
	Cluster                  string
	InstanceIdentityDocument string
	TotalResources           []Resource
	Attributes               []Attribute
	Tags                     []Tag
}

// UpdateClusterInput describes mutations to a cluster's settings and
// execute-command configuration. A nil Settings leaves the settings unchanged;
// a nil Configuration leaves the configuration unchanged.
type UpdateClusterInput struct {
	Cluster       string
	Settings      []Setting
	Configuration json.RawMessage
}

// ExecuteCommandInput describes an execute-command request against a running
// task's container.
type ExecuteCommandInput struct {
	Cluster     string
	Task        string
	Container   string
	Command     string
	Interactive bool
}

// ExecuteCommandResult is the resolved target and synthetic SSM session returned
// by ExecuteCommand.
type ExecuteCommandResult struct {
	ClusterARN    string
	ContainerARN  string
	ContainerName string
	TaskARN       string
	Interactive   bool
	Session       Session
}

// ECS is the interface an ECS provider implementation must satisfy.
//
//cloudemu:primary
type ECS interface {
	CreateCluster(ctx context.Context, in CreateClusterInput) (*Cluster, error)
	ListClusters(ctx context.Context) ([]Cluster, error)
	DescribeClusters(ctx context.Context, ids []string) ([]Cluster, []Failure, error)
	DeleteCluster(ctx context.Context, id string) (*Cluster, error)

	RegisterTaskDefinition(ctx context.Context, in RegisterTaskDefinitionInput) (*TaskDefinition, error)
	ListTaskDefinitions(ctx context.Context, familyPrefix, status, sortOrder string) ([]TaskDefinition, error)
	DescribeTaskDefinition(ctx context.Context, id string) (*TaskDefinition, error)
	DeregisterTaskDefinition(ctx context.Context, id string) (*TaskDefinition, error)

	RunTask(ctx context.Context, in RunTaskInput) ([]Task, []Failure, error)
	StopTask(ctx context.Context, cluster, task, reason string) (*Task, error)
	ListTasks(ctx context.Context, cluster, family, desiredStatus, serviceName string) ([]Task, error)
	DescribeTasks(ctx context.Context, cluster string, ids []string) ([]Task, []Failure, error)

	CreateService(ctx context.Context, in CreateServiceInput) (*Service, error)
	UpdateService(ctx context.Context, in UpdateServiceInput) (*Service, error)
	ListServices(ctx context.Context, cluster string) ([]Service, error)
	DescribeServices(ctx context.Context, cluster string, ids []string) ([]Service, []Failure, error)
	DeleteService(ctx context.Context, cluster, service string, force bool) (*Service, error)

	ListContainerInstances(ctx context.Context, cluster string) ([]ContainerInstance, error)
	DescribeContainerInstances(ctx context.Context, cluster string, ids []string) ([]ContainerInstance, []Failure, error)
	RegisterContainerInstance(ctx context.Context, in RegisterContainerInstanceInput) (*ContainerInstance, error)
	DeregisterContainerInstance(ctx context.Context, cluster, containerInstance string, force bool) (*ContainerInstance, error)
	UpdateContainerInstancesState(ctx context.Context, cluster string, ids []string, status string) (
		[]ContainerInstance, []Failure, error)

	UpdateCluster(ctx context.Context, in UpdateClusterInput) (*Cluster, error)
	UpdateClusterSettings(ctx context.Context, cluster string, settings []Setting) (*Cluster, error)
	PutClusterCapacityProviders(ctx context.Context, cluster string, capacityProviders []string,
		defaultStrategy []CapacityProviderStrategyItem) (*Cluster, error)

	TagResource(ctx context.Context, resourceARN string, tags []Tag) error
	UntagResource(ctx context.Context, resourceARN string, tagKeys []string) error
	ListTagsForResource(ctx context.Context, resourceARN string) ([]Tag, error)

	CreateCapacityProvider(ctx context.Context, in CreateCapacityProviderInput) (*CapacityProvider, error)
	DescribeCapacityProviders(ctx context.Context, cluster string, ids []string) ([]CapacityProvider, []Failure, error)
	UpdateCapacityProvider(ctx context.Context, in UpdateCapacityProviderInput) (*CapacityProvider, error)
	DeleteCapacityProvider(ctx context.Context, cluster, capacityProvider string) (*CapacityProvider, error)

	PutAccountSetting(ctx context.Context, name, value string) (*AccountSetting, error)
	PutAccountSettingDefault(ctx context.Context, name, value string) (*AccountSetting, error)
	ListAccountSettings(ctx context.Context) ([]AccountSetting, error)
	DeleteAccountSetting(ctx context.Context, name string) (*AccountSetting, error)

	PutAttributes(ctx context.Context, cluster string, attrs []Attribute) ([]Attribute, error)
	DeleteAttributes(ctx context.Context, cluster string, attrs []Attribute) ([]Attribute, error)
	ListAttributes(ctx context.Context, cluster, targetType, attributeName, attributeValue string) ([]Attribute, error)

	ListTaskDefinitionFamilies(ctx context.Context, familyPrefix, status string) ([]string, error)

	ExecuteCommand(ctx context.Context, in ExecuteCommandInput) (*ExecuteCommandResult, error)
}
