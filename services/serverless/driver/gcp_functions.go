package driver

import (
	"context"
	"time"
)

// GCPFunctions is an optional capability only GCP Cloud Functions has: the
// parts of its API the portable functions have no fields for, which are the
// 2nd gen functions and the metadata of the 1st gen ones.
//
// A name is "projects/{p}/locations/{l}/functions/{f}". A 2nd gen function is
// also a portable function under its short name {f}, which is how it is
// invoked, so the two generations never share a name.
//
// An update mask lists field paths in their JSON form
// ("serviceConfig.maxInstanceCount"). A listed field that is unset in the
// update is cleared. Without a mask only the set fields are written.
type GCPFunctions interface {
	// CreateGen2Function deploys fn and the Cloud Run service behind it. Source
	// uploaded through SourceUploads is used up.
	CreateGen2Function(ctx context.Context, name string, fn Gen2Function) (*Gen2Function, error)
	GetGen2Function(ctx context.Context, name string) (*Gen2Function, error)
	// ListGen2Functions returns every 2nd gen function, ordered by name.
	ListGen2Functions(ctx context.Context) ([]Gen2Function, error)
	// UpdateGen2Function merges fn into the function under mask and redeploys
	// it, which cuts a new revision.
	UpdateGen2Function(ctx context.Context, name string, fn Gen2Function, mask []string) (*Gen2Function, error)
	// DeleteGen2Function removes a function and its Cloud Run service, and
	// returns what the function was. Its ServiceConfig.Service is empty when
	// the service name belongs to somebody else by now.
	DeleteGen2Function(ctx context.Context, name string) (*Gen2Function, error)

	// PutGen1Metadata is the last step of a 1st gen create. It fills in what the
	// caller left unset.
	PutGen1Metadata(ctx context.Context, name string, meta Gen1Metadata) error
	// HoldGen1Function holds the function for one patch until release.
	// The calls of that patch take the returned context; other writes of the
	// function's 1st gen metadata wait.
	HoldGen1Function(ctx context.Context, name string) (held context.Context, release func())
	// BumpGen1Metadata is the last step of a 1st gen update: it merges meta
	// under mask and starts the next version with a build of its own.
	BumpGen1Metadata(ctx context.Context, name string, meta Gen1Metadata, mask []string) error
	// DeleteGen1Metadata is the last step of a 1st gen delete. A function
	// without metadata is not an error.
	DeleteGen1Metadata(ctx context.Context, name string) error
	// Gen1Metadata returns the metadata of a function. One created through the
	// portable API has none and gets the defaults of a first version.
	Gen1Metadata(ctx context.Context, name string) (*Gen1Metadata, error)
	// ListGen1Metadata returns the stored metadata, ordered by name.
	ListGen1Metadata(ctx context.Context) ([]Gen1Metadata, error)

	// NewFunctionID returns the id of a function to create under parent, from its
	// resource name in the body or the functionId parameter, and checks that the
	// location offers the generation.
	NewFunctionID(parent, name, functionID string, generation FunctionGeneration) (string, error)
	// ValidateGen1Function applies the rules of a 1st gen create to the runtime
	// and the trigger, before any source is staged or fetched.
	ValidateGen1Function(runtime string, trigger Gen1Trigger) error
	// ValidateGen1Deployment applies the rules of a 1st gen create to everything
	// the request says, before any source is staged or fetched.
	ValidateGen1Deployment(cfg FunctionConfig, meta Gen1Metadata, trigger Gen1Trigger) error
	// CheckGen1Name refuses the full name of a 2nd gen function, which the v1 API
	// does not know.
	CheckGen1Name(ctx context.Context, name string) error
	// NewGen1Function fills in the memory and the timeout of a new 1st gen
	// function. One made from uploaded source has to name its entry point.
	NewGen1Function(ctx context.Context, cfg *FunctionConfig, fromSource bool) error
	// NewGen1Deployment fills in the deployment defaults of a new 1st gen
	// function. The entry point of a function that names none is its id.
	NewGen1Deployment(ctx context.Context, cfg *FunctionConfig) error
	// PrepareGen1Update turns a v1 patch into the values to write, and applies
	// the rules to the function it would leave, before anything is written. A
	// field the mask names and the patch leaves out takes its default.
	PrepareGen1Update(ctx context.Context, name string, cfg *FunctionConfig, meta *Gen1Metadata, mask []string) error
	// CheckFunctionRevision returns NotFound when a get names a version a 1st
	// gen function does not have.
	CheckFunctionRevision(name, requested, current string) error
	// CheckSourceDigest returns NotFound when a download URL was made for a
	// source archive the function no longer has. An empty want checks nothing.
	CheckSourceDigest(name, want, current string) error
	// FunctionOrderDescending validates one orderBy term of a v2 list and returns
	// its direction. scalar reports that the field can be ordered by.
	FunctionOrderDescending(field, direction string, scalar bool) (bool, error)
	// FunctionSource returns the deployment package of a function at a version.
	// A version other than "" must be the one the function is at.
	FunctionSource(ctx context.Context, name, version string) ([]byte, error)
	// GenerateGen2UploadURL mints an upload token for a v2 deploy and returns
	// where in Cloud Storage the upload goes.
	GenerateGen2UploadURL(ctx context.Context, project string) (token string, source Gen2StorageSource, err error)
	// Locations lists the regions the service is offered in.
	Locations() []string
	// LocationGenerations lists the generations a region offers.
	LocationGenerations(location string) []FunctionGeneration
	// DefaultLocation is the region of a function created without one.
	DefaultLocation() string
	// GetDefaultServiceAccount returns the resource name of the service account
	// that builds of a project run as.
	GetDefaultServiceAccount(ctx context.Context, project string) (string, error)
	// ListRuntimes lists the language runtimes of both generations.
	ListRuntimes(ctx context.Context) ([]GCPRuntime, error)
}

// Gen2Function is a 2nd gen function. The service fills in Name, Environment,
// State, URL, the times and Revision.
type Gen2Function struct {
	Name          string             `json:"name"`
	Environment   string             `json:"environment,omitempty"`
	Description   string             `json:"description,omitempty"`
	State         string             `json:"state,omitempty"`
	URL           string             `json:"url,omitempty"`
	KMSKeyName    string             `json:"kmsKeyName,omitempty"`
	Labels        map[string]string  `json:"labels,omitempty"`
	BuildConfig   *Gen2BuildConfig   `json:"buildConfig,omitempty"`
	ServiceConfig *Gen2ServiceConfig `json:"serviceConfig,omitempty"`
	EventTrigger  *Gen2EventTrigger  `json:"eventTrigger,omitempty"`
	CreateTime    time.Time          `json:"createTime,omitzero"`
	UpdateTime    time.Time          `json:"updateTime,omitzero"`
	// Revision counts the deploys, from 1.
	Revision int `json:"revision,omitempty"`
}

// Gen2BuildConfig is how a 2nd gen function is built. The service fills in
// Build.
type Gen2BuildConfig struct {
	Build                string            `json:"build,omitempty"`
	Runtime              string            `json:"runtime,omitempty"`
	EntryPoint           string            `json:"entryPoint,omitempty"`
	Source               *Gen2Source       `json:"source,omitempty"`
	DockerRegistry       string            `json:"dockerRegistry,omitempty"`
	DockerRepository     string            `json:"dockerRepository,omitempty"`
	EnvironmentVariables map[string]string `json:"environmentVariables,omitempty"`
	ServiceAccount       string            `json:"serviceAccount,omitempty"`
	WorkerPool           string            `json:"workerPool,omitempty"`
	SourceToken          string            `json:"sourceToken,omitempty"`
	// At most one of the update policies is set. OnDeployUpdatePolicy holds only
	// an output-only runtimeVersion, which the emulator does not resolve.
	AutomaticUpdatePolicy bool `json:"automaticUpdatePolicy,omitempty"`
	OnDeployUpdatePolicy  bool `json:"onDeployUpdatePolicy,omitempty"`
}

// Gen2Source is where the source of a build is: one of the fields is set.
// GitURI is only reported for a 1st gen function.
type Gen2Source struct {
	StorageSource *Gen2StorageSource `json:"storageSource,omitempty"`
	RepoSource    *Gen2RepoSource    `json:"repoSource,omitempty"`
	GitURI        string             `json:"gitUri,omitempty"`
}

// Gen2RepoSource is a source in Cloud Source Repositories.
type Gen2RepoSource struct {
	ProjectID  string `json:"projectId,omitempty"`
	RepoName   string `json:"repoName,omitempty"`
	BranchName string `json:"branchName,omitempty"`
	TagName    string `json:"tagName,omitempty"`
	CommitSHA  string `json:"commitSha,omitempty"`
	Dir        string `json:"dir,omitempty"`
	// InvertRegex builds the revisions that do not match the branch or tag.
	InvertRegex bool `json:"invertRegex,omitempty"`
}

// Gen2StorageSource is a source zip in Cloud Storage.
type Gen2StorageSource struct {
	Bucket     string `json:"bucket,omitempty"`
	Object     string `json:"object,omitempty"`
	Generation int64  `json:"generation,omitempty"`
	// SourceUploadURL is the upload URL a 1st gen function was deployed from.
	SourceUploadURL string `json:"sourceUploadUrl,omitempty"`
}

// Gen2ServiceConfig is the Cloud Run service behind a 2nd gen function. The
// service fills in Service, URI and Revision.
type Gen2ServiceConfig struct {
	Service                       string            `json:"service,omitempty"`
	URI                           string            `json:"uri,omitempty"`
	Revision                      string            `json:"revision,omitempty"`
	ServiceAccountEmail           string            `json:"serviceAccountEmail,omitempty"`
	AvailableMemory               string            `json:"availableMemory,omitempty"`
	AvailableCPU                  string            `json:"availableCpu,omitempty"`
	TimeoutSeconds                int               `json:"timeoutSeconds,omitempty"`
	IngressSettings               string            `json:"ingressSettings,omitempty"`
	EnvironmentVariables          map[string]string `json:"environmentVariables,omitempty"`
	MaxInstanceCount              int               `json:"maxInstanceCount,omitempty"`
	MinInstanceCount              int               `json:"minInstanceCount,omitempty"`
	MaxInstanceRequestConcurrency int               `json:"maxInstanceRequestConcurrency,omitempty"`
	// AllTrafficOnLatestRevision defaults to true, so an unset one differs from
	// false.
	AllTrafficOnLatestRevision *bool              `json:"allTrafficOnLatestRevision,omitempty"`
	SecretEnvironmentVariables []Gen2SecretEnv    `json:"secretEnvironmentVariables,omitempty"`
	SecretVolumes              []Gen2SecretVolume `json:"secretVolumes,omitempty"`
	VPCConnector               string             `json:"vpcConnector,omitempty"`
	VPCConnectorEgressSettings string             `json:"vpcConnectorEgressSettings,omitempty"`
	BinaryAuthorizationPolicy  string             `json:"binaryAuthorizationPolicy,omitempty"`
	SecurityLevel              string             `json:"securityLevel,omitempty"`
	DirectVPCEgress            string             `json:"directVpcEgress,omitempty"`

	DirectVPCNetworkInterface []Gen2NetworkInterface `json:"directVpcNetworkInterface,omitempty"`
}

// Gen2NetworkInterface is one direct VPC egress interface.
type Gen2NetworkInterface struct {
	Network    string   `json:"network,omitempty"`
	Subnetwork string   `json:"subnetwork,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// Gen2SecretEnv is an environment variable read from Secret Manager.
type Gen2SecretEnv struct {
	Key       string `json:"key,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Version   string `json:"version,omitempty"`
}

// Gen2SecretVolume mounts versions of a secret as files.
type Gen2SecretVolume struct {
	MountPath string              `json:"mountPath,omitempty"`
	ProjectID string              `json:"projectId,omitempty"`
	Secret    string              `json:"secret,omitempty"`
	Versions  []Gen2SecretVersion `json:"versions,omitempty"`
}

// Gen2SecretVersion is one file of a Gen2SecretVolume.
type Gen2SecretVersion struct {
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
}

// Gen2EventTrigger is the Eventarc trigger of a 2nd gen function. The service
// fills in Trigger.
type Gen2EventTrigger struct {
	Trigger             string            `json:"trigger,omitempty"`
	TriggerRegion       string            `json:"triggerRegion,omitempty"`
	EventType           string            `json:"eventType,omitempty"`
	EventFilters        []Gen2EventFilter `json:"eventFilters,omitempty"`
	PubsubTopic         string            `json:"pubsubTopic,omitempty"`
	ServiceAccountEmail string            `json:"serviceAccountEmail,omitempty"`
	RetryPolicy         string            `json:"retryPolicy,omitempty"`
	// Service is the hostname of the event source of a 1st gen function.
	Service string `json:"service,omitempty"`
	// Channel is the Eventarc channel that carries partner events.
	Channel string `json:"channel,omitempty"`
}

// Gen2EventFilter matches one attribute of an event.
type Gen2EventFilter struct {
	Attribute string `json:"attribute,omitempty"`
	Operator  string `json:"operator,omitempty"`
	Value     string `json:"value,omitempty"`
}

// Gen1Metadata is what the v1 API reports of a function besides its portable
// fields. The service fills in Name, BuildID and Version.
type Gen1Metadata struct {
	Name string `json:"name"`
	// Version counts the deploys, from 1.
	Version                    int64                 `json:"version,omitempty"`
	BuildID                    string                `json:"buildId,omitempty"`
	ServiceAccountEmail        string                `json:"serviceAccountEmail,omitempty"`
	IngressSettings            string                `json:"ingressSettings,omitempty"`
	DockerRegistry             string                `json:"dockerRegistry,omitempty"`
	Description                string                `json:"description,omitempty"`
	EventTrigger               *Gen1EventTrigger     `json:"eventTrigger,omitempty"`
	SourceRepository           *Gen1SourceRepository `json:"sourceRepository,omitempty"`
	SourceArchiveURL           string                `json:"sourceArchiveUrl,omitempty"`
	SourceUploadURL            string                `json:"sourceUploadUrl,omitempty"`
	MaxInstances               int                   `json:"maxInstances,omitempty"`
	MinInstances               int                   `json:"minInstances,omitempty"`
	VPCConnector               string                `json:"vpcConnector,omitempty"`
	VPCConnectorEgressSettings string                `json:"vpcConnectorEgressSettings,omitempty"`
	// Timeout is the timeout as a Duration when it has a fraction of a second;
	// the portable function keeps whole seconds.
	Timeout string `json:"timeout,omitempty"`
}

// Gen1EventTrigger is the event a 1st gen function runs on.
type Gen1EventTrigger struct {
	EventType     string             `json:"eventType,omitempty"`
	Resource      string             `json:"resource,omitempty"`
	Service       string             `json:"service,omitempty"`
	FailurePolicy *Gen1FailurePolicy `json:"failurePolicy,omitempty"`
}

// Gen1FailurePolicy asks for retries of a failed run when Retry is not nil.
type Gen1FailurePolicy struct {
	Retry map[string]any `json:"retry,omitempty"` //clonegen:tree
}

// Gen1SourceRepository is a deploy source in Cloud Source Repositories.
type Gen1SourceRepository struct {
	URL         string `json:"url,omitempty"`
	DeployedURL string `json:"deployedUrl,omitempty"`
}

// FunctionGeneration is the generation of a Cloud Function, which decides the
// API version it is managed through.
type FunctionGeneration string

// The generations of a Cloud Function.
const (
	FunctionGen1 FunctionGeneration = "gen1"
	FunctionGen2 FunctionGeneration = "gen2"
)

const (
	// FunctionOperationService is the Service of a Cloud Functions operation
	// record.
	FunctionOperationService = "cloudfunctions"

	// FunctionGen2OperationPrefix starts the id of every v2 operation. Cloud Run
	// polls its operations at the same path, so the prefix tells whose one is.
	FunctionGen2OperationPrefix = "cf2-"

	// Gen2UploadBucketPrefix starts the name of the bucket that the source zip
	// of a v2 generateUploadUrl call is in; the project id follows. The object
	// is the token of the upload with ".zip" behind it.
	Gen2UploadBucketPrefix = "gcf-v2-uploads-"
)

// FunctionOperationDetail is the Detail of a Cloud Functions operation record.
type FunctionOperationDetail struct {
	Generation FunctionGeneration `json:"generation"`
	// Stages are the deploy stages the operation of a 2nd gen function reports.
	Stages []string `json:"stages,omitempty"`
}

// FunctionGen1Result is the Result of the operation of a 1st gen create or
// update. The Result of a 2nd gen one is a Gen2Function.
type FunctionGen1Result struct {
	Info     FunctionInfo `json:"info"`
	Metadata Gen1Metadata `json:"metadata"`
}

// Gen1Trigger describes the trigger of a 1st gen function. Event holds the
// eventTrigger of an event-driven function and is nil for an HTTP one.
type Gen1Trigger struct {
	HTTPS bool
	Event *Gen1EventTrigger
}

// GCPRuntime is one language runtime available to one generation of functions.
// The dates are zero when Google has not published them.
type GCPRuntime struct {
	Name             string
	DisplayName      string
	Environment      string
	Stage            string
	DeprecationDate  time.Time
	DecommissionDate time.Time
}
