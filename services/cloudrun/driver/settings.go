package driver

// The messages of this file are settings Cloud Run stores and returns as the
// caller sent them. Their JSON names are those of the v2 API.

// ServiceSettings are the settings of a service that its revisions do not carry.
type ServiceSettings struct {
	BinaryAuthorization *BinaryAuthorization `json:"binaryAuthorization,omitempty"`
	BuildConfig         *BuildConfig         `json:"buildConfig,omitempty"`
	DefaultURIDisabled  bool                 `json:"defaultUriDisabled,omitempty"`
	IAPEnabled          bool                 `json:"iapEnabled,omitempty"`
	SSHEnabled          *bool                `json:"sshEnabled,omitempty"`
	MultiRegionSettings *MultiRegionSettings `json:"multiRegionSettings,omitempty"`
}

// RevisionSettings are the settings of a service's revision template, and of the
// revisions cut from it.
type RevisionSettings struct {
	TaskSettings

	EncryptionKeyRevocationAction string       `json:"encryptionKeyRevocationAction,omitempty"` // PREVENT_NEW / SHUTDOWN
	EncryptionKeyShutdownDuration string       `json:"encryptionKeyShutdownDuration,omitempty"`
	HealthCheckDisabled           bool         `json:"healthCheckDisabled,omitempty"`
	ServiceMesh                   *ServiceMesh `json:"serviceMesh,omitempty"`
	Client                        string       `json:"client,omitempty"`
	ClientVersion                 string       `json:"clientVersion,omitempty"`
}

// JobSettings are the settings of a job that its executions do not carry.
type JobSettings struct {
	BinaryAuthorization *BinaryAuthorization `json:"binaryAuthorization,omitempty"`
	Client              string               `json:"client,omitempty"`
	ClientVersion       string               `json:"clientVersion,omitempty"`
	StartExecutionToken string               `json:"startExecutionToken,omitempty"`
	RunExecutionToken   string               `json:"runExecutionToken,omitempty"`
}

// ExecutionSettings are the metadata a job gives each of its executions.
type ExecutionSettings struct {
	Labels        map[string]string `json:"labels,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty"`
	Client        string            `json:"client,omitempty"`
	ClientVersion string            `json:"clientVersion,omitempty"`
}

// TaskSettings are the settings of a job's task template. A revision template
// has them too.
type TaskSettings struct {
	Volumes                    []Volume      `json:"volumes,omitempty"`
	EncryptionKey              string        `json:"encryptionKey,omitempty"`
	NodeSelector               *NodeSelector `json:"nodeSelector,omitempty"`
	GPUZonalRedundancyDisabled *bool         `json:"gpuZonalRedundancyDisabled,omitempty"`
}

// BinaryAuthorization selects the policy that deployed images must meet: the
// project's default one or the named one.
type BinaryAuthorization struct {
	UseDefault              *bool  `json:"useDefault,omitempty"`
	Policy                  string `json:"policy,omitempty"`
	BreakglassJustification string `json:"breakglassJustification,omitempty"`
}

// BuildConfig describes how the source of a Cloud Run function is built.
type BuildConfig struct {
	SourceLocation         string            `json:"sourceLocation,omitempty"`
	FunctionTarget         string            `json:"functionTarget,omitempty"`
	ImageURI               string            `json:"imageUri,omitempty"`
	BaseImage              string            `json:"baseImage,omitempty"`
	EnableAutomaticUpdates bool              `json:"enableAutomaticUpdates,omitempty"`
	WorkerPool             string            `json:"workerPool,omitempty"`
	EnvironmentVariables   map[string]string `json:"environmentVariables,omitempty"`
	ServiceAccount         string            `json:"serviceAccount,omitempty"`
}

// MultiRegionSettings lists the regions of a multi-region service.
type MultiRegionSettings struct {
	Regions       []string `json:"regions,omitempty"`
	MultiRegionID string   `json:"multiRegionId,omitempty"`
}

// NodeSelector names the GPU type attached to each instance.
type NodeSelector struct {
	Accelerator string `json:"accelerator,omitempty"`
}

// ServiceMesh names the mesh a revision joins.
type ServiceMesh struct {
	Mesh string `json:"mesh,omitempty"`
}

// Volume is storage the containers of a template can mount. It has one source.
type Volume struct {
	Name             string                `json:"name,omitempty"`
	Secret           *SecretVolumeSource   `json:"secret,omitempty"`
	CloudSQLInstance *CloudSQLInstance     `json:"cloudSqlInstance,omitempty"`
	EmptyDir         *EmptyDirVolumeSource `json:"emptyDir,omitempty"`
	NFS              *NFSVolumeSource      `json:"nfs,omitempty"`
	GCS              *GCSVolumeSource      `json:"gcs,omitempty"`
}

// SecretVolumeSource fills a volume with versions of a Secret Manager secret.
type SecretVolumeSource struct {
	Secret      string          `json:"secret,omitempty"`
	Items       []VersionToPath `json:"items,omitempty"`
	DefaultMode int             `json:"defaultMode,omitempty"`
}

// VersionToPath puts one secret version in the file at Path.
type VersionToPath struct {
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Mode    int    `json:"mode,omitempty"`
}

// CloudSQLInstance connects to Cloud SQL instances by connection name.
type CloudSQLInstance struct {
	Instances []string `json:"instances,omitempty"`
}

// EmptyDirVolumeSource is ephemeral storage the containers share.
type EmptyDirVolumeSource struct {
	Medium    string `json:"medium,omitempty"` // MEMORY / DISK
	SizeLimit string `json:"sizeLimit,omitempty"`
}

// NFSVolumeSource is a path that an NFS server exports.
type NFSVolumeSource struct {
	Server   string `json:"server,omitempty"`
	Path     string `json:"path,omitempty"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// GCSVolumeSource is a Cloud Storage bucket.
type GCSVolumeSource struct {
	Bucket       string   `json:"bucket,omitempty"`
	ReadOnly     bool     `json:"readOnly,omitempty"`
	MountOptions []string `json:"mountOptions,omitempty"`
}

// VolumeMount puts the volume called Name at MountPath in a container.
type VolumeMount struct {
	Name      string `json:"name,omitempty"`
	MountPath string `json:"mountPath,omitempty"`
	SubPath   string `json:"subPath,omitempty"`
}

// Probe is a periodic health check of a container. It has one action.
type Probe struct {
	InitialDelaySeconds int              `json:"initialDelaySeconds,omitempty"`
	TimeoutSeconds      int              `json:"timeoutSeconds,omitempty"`
	PeriodSeconds       int              `json:"periodSeconds,omitempty"`
	FailureThreshold    int              `json:"failureThreshold,omitempty"`
	HTTPGet             *HTTPGetAction   `json:"httpGet,omitempty"`
	TCPSocket           *TCPSocketAction `json:"tcpSocket,omitempty"`
	GRPC                *GRPCAction      `json:"grpc,omitempty"`
}

// HTTPGetAction probes with an HTTP GET request.
type HTTPGetAction struct {
	Path        string       `json:"path,omitempty"`
	HTTPHeaders []HTTPHeader `json:"httpHeaders,omitempty"`
	Port        int          `json:"port,omitempty"`
}

// HTTPHeader is one header of a probe request.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// TCPSocketAction probes by opening a TCP connection.
type TCPSocketAction struct {
	Port int `json:"port,omitempty"`
}

// GRPCAction probes with the gRPC health checking protocol.
type GRPCAction struct {
	Port    int    `json:"port,omitempty"`
	Service string `json:"service,omitempty"`
}

// SourceCode is the Cloud Storage object a container runs its source from.
type SourceCode struct {
	Bucket     string
	Object     string
	Generation int64 // 0 means the latest
}
