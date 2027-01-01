// Package driver defines the interface for serverless function service implementations.
package driver

import (
	"context"
	"time"
)

// FunctionVersion represents a published version of a function.
type FunctionVersion struct {
	FunctionName string
	Version      string // "1", "2", etc. or "$LATEST"
	Description  string
	CodeSHA256   string
	CreatedAt    string
	// RevisionID is the revision the version was published from.
	RevisionID string
	// Config fields snapshotted at publish time. A published version is
	// immutable, so these reflect the function state when it was cut, not the
	// current $LATEST configuration.
	Runtime string
	Handler string
	Memory  int
	Timeout int
	Role    string
	// CodeSize is the deployment-package size (bytes) the version was cut
	// from. Like CodeSHA256 it is frozen at publish time, so a later
	// UpdateFunctionCode on $LATEST does not change a published version's size.
	CodeSize int64
	// Environment is the environment-variable set snapshotted at publish time.
	Environment map[string]string
	// State, StateReason, StateReasonCode and LastUpdateStatus are a published
	// version's own lifecycle. A published version is immutable, so it does not
	// follow later $LATEST updates: it is Active/Successful, except the version
	// CreateFunction(Publish=true) cuts, which is Pending with the function until
	// creation completes. Empty for $LATEST (read FunctionInfo) and for a
	// backend that does not model the lifecycle.
	State            string
	StateReason      string
	StateReasonCode  string
	LastUpdateStatus string
}

// PermissionStatement is one statement of a function's resource-based policy,
// added via AddPermission (Terraform's aws_lambda_permission).
type PermissionStatement struct {
	StatementID string
	Action      string
	Principal   string
	SourceARN   string
	// SourceAccount, PrincipalOrgID and EventSourceToken narrow the grant to
	// a source account, an AWS Organization, or an Alexa skill token.
	SourceAccount    string
	PrincipalOrgID   string
	EventSourceToken string
	// FunctionURLAuthType ("NONE" or "AWS_IAM") limits a
	// lambda:InvokeFunctionUrl grant to function URLs of that auth type.
	FunctionURLAuthType string
	// InvokedViaFunctionURL limits a lambda:InvokeFunction grant to calls
	// made through a function URL.
	InvokedViaFunctionURL bool
}

// FunctionURLConfig is a Lambda Function URL configuration. Function URLs are
// an AWS-specific concept (not part of the portable Serverless interface), so
// providers expose them through an optional type assertion rather than the
// shared driver.
type FunctionURLConfig struct {
	FunctionName string
	Qualifier    string
	FunctionArn  string
	FunctionURL  string
	AuthType     string // "NONE" or "AWS_IAM"
	InvokeMode   string // "BUFFERED" or "RESPONSE_STREAM"
	Cors         *FunctionURLCors
	CreationTime string
	LastModified string
}

// FunctionURLRequest is a Function URL resolved for one inbound invoke request.
type FunctionURLRequest struct {
	Config FunctionURLConfig
	// Time is when the request arrived, on the provider clock. The invoke
	// event's requestContext carries it.
	Time time.Time
}

// FunctionURLCors is the CORS configuration of a Function URL.
type FunctionURLCors struct {
	AllowCredentials bool
	AllowHeaders     []string
	AllowMethods     []string
	AllowOrigins     []string
	ExposeHeaders    []string
	MaxAge           int
}

// AliasConfig configures a function alias.
type AliasConfig struct {
	FunctionName    string
	Name            string
	FunctionVersion string
	Description     string
	RoutingConfig   *AliasRoutingConfig // for weighted aliases
}

// Version-weight bounds real Lambda enforces on an alias's
// AdditionalVersionWeights: each weight is a traffic fraction in [0.0, 1.0], and
// the additional weights sum to at most 1.0 (the remainder is the primary
// version's share).
const (
	MinVersionWeight = 0.0
	MaxVersionWeight = 1.0
)

// AliasRoutingConfig defines weighted routing between versions. It mirrors the
// AWS Lambda AliasRoutingConfiguration shape: AdditionalVersionWeights maps a
// published version to the fraction of traffic (0.0-1.0) it receives; the
// remaining traffic goes to the alias's primary FunctionVersion.
type AliasRoutingConfig struct {
	AdditionalVersionWeights map[string]float64
}

// Alias represents a function alias.
type Alias struct {
	FunctionName    string
	Name            string
	FunctionVersion string
	Description     string
	RoutingConfig   *AliasRoutingConfig
	AliasARN        string
	CreatedAt       string
	// RevisionID changes on every alias mutation (create/update).
	RevisionID string
}

// LayerConfig configures a new layer version.
type LayerConfig struct {
	Name               string
	Description        string
	Content            []byte
	CompatibleRuntimes []string
	// CompatibleArchitectures is the list of instruction-set architectures
	// ("x86_64", "arm64") the layer supports.
	CompatibleArchitectures []string
	// LicenseInfo is the layer's software license (an SPDX identifier, a
	// license URL, or the full license text).
	LicenseInfo string
}

// LayerVersion represents a published layer version.
type LayerVersion struct {
	Name               string
	Version            int
	Description        string
	ContentSHA256      string
	ContentSize        int64
	CompatibleRuntimes []string
	// CompatibleArchitectures is the list of instruction-set architectures
	// ("x86_64", "arm64") the layer supports.
	CompatibleArchitectures []string
	// LicenseInfo is the layer's software license.
	LicenseInfo string
	CreatedAt   string
	ARN         string
	// Location is a new link to the zip on every PublishLayerVersion and
	// GetLayerVersion. It is never stored, and only AWS Lambda sets it.
	Location LayerLocation `json:"-"`
}

// LayerPermissionStatement is one statement of a layer version's resource-based
// policy, added via AddLayerVersionPermission. It grants another account (or an
// organization, or all accounts) permission to use a published layer version.
// Layer version permissions are an AWS Lambda-only concept (no Azure Functions
// or GCP Cloud Functions equivalent), so, like PermissionStatement, the data
// struct lives on the shared driver package but the methods that manage it are
// exposed through an AWS-only optional interface (type-asserted by the AWS
// Lambda server handler) rather than the portable Serverless interface.
type LayerPermissionStatement struct {
	StatementID string
	Action      string
	Principal   string
	// OrganizationID, when set with Principal "*", scopes the grant to accounts
	// within this AWS Organization instead of every AWS account.
	OrganizationID string
}

// ConcurrencyConfig configures function concurrency.
type ConcurrencyConfig struct {
	FunctionName                 string
	ReservedConcurrentExecutions int
}

// ProvisionedConcurrencyConfig is a function's provisioned-concurrency
// configuration (AWS Lambda PutProvisionedConcurrencyConfig), scoped to a
// published version or alias via Qualifier ($LATEST/unqualified is rejected:
// provisioned concurrency can only be attached to an immutable qualifier). It
// has no Azure Functions or GCP Cloud Functions equivalent, so it is kept off
// the portable Serverless interface and applied/read through an AWS-only
// optional interface, the same way EventInvokeConfig is.
type ProvisionedConcurrencyConfig struct {
	FunctionName string
	// Qualifier is the published version number or alias name the config is
	// attached to.
	Qualifier string
	// FunctionArn is the qualified function ARN echoed back in the response.
	FunctionArn string
	// RequestedProvisionedConcurrentExecutions is the amount requested by Put.
	RequestedProvisionedConcurrentExecutions int
	// AvailableProvisionedConcurrentExecutions is the amount currently usable.
	// The emulator allocates synchronously, so it always equals Requested once
	// Status is READY.
	AvailableProvisionedConcurrentExecutions int
	// AllocatedProvisionedConcurrentExecutions is the amount actually
	// allocated. The emulator allocates synchronously, so it always equals
	// Requested once Status is READY.
	AllocatedProvisionedConcurrentExecutions int
	// Status is the allocation status: "IN_PROGRESS", "READY" or "FAILED". The
	// emulator has no real cold-start pool, so it settles to READY immediately.
	Status string
	// StatusReason explains a non-READY Status.
	StatusReason string
	// LastModified is the ISO 8601 timestamp of the last Put.
	LastModified string
}

// VPCConfig is a function's networking configuration (AWS Lambda VpcConfig).
type VPCConfig struct {
	SubnetIDs        []string
	SecurityGroupIDs []string
	// VpcID is the VPC that AWS resolves from the configured subnets and echoes
	// back in VpcConfigResponse. This emulator does not model the EC2 subnet->VPC
	// mapping, so it is left empty unless a caller sets it.
	VpcID string
}

// DeadLetterConfig is a function's dead-letter queue target (AWS Lambda).
type DeadLetterConfig struct {
	TargetArn string
}

// TracingConfig is a function's AWS X-Ray tracing configuration. Mode is
// "Active" or "PassThrough" (the create-time default).
type TracingConfig struct {
	Mode string
}

// Destination is one async-invoke destination target (AWS Lambda Destination):
// an SQS queue, SNS topic, Lambda function, or EventBridge event bus ARN that a
// finished asynchronous invocation is routed to.
type Destination struct {
	Destination string // target ARN
}

// DestinationConfig routes the result of an asynchronous invocation (AWS Lambda
// DestinationConfig): OnSuccess receives successful invocations, OnFailure
// receives invocations that failed after exhausting their retries. Either may be
// nil (no destination configured for that outcome).
type DestinationConfig struct {
	OnSuccess *Destination
	OnFailure *Destination
}

// EventInvokeConfig is a function's asynchronous-invocation configuration (AWS
// Lambda PutFunctionEventInvokeConfig), scoped to a version or alias via
// Qualifier. It has no Azure Functions or GCP Cloud Functions equivalent, so it
// is kept off the portable Serverless interface and applied/read through an
// AWS-only optional interface, the same way Function URLs and DeadLetterConfig
// are.
type EventInvokeConfig struct {
	FunctionName string
	// Qualifier scopes the config to a published version or alias; empty (or
	// "$LATEST") is the unqualified function config.
	Qualifier string
	// FunctionArn is the qualified function ARN echoed back in the response.
	FunctionArn string
	// MaximumRetryAttempts is the number of times Lambda retries a failed
	// asynchronous invocation (0-2) before routing the event to the DLQ /
	// OnFailure destination. Nil means the AWS default of 2.
	MaximumRetryAttempts *int
	// MaximumEventAgeInSeconds is how long (60-21600) Lambda keeps an
	// unprocessed asynchronous event before discarding it. Nil means unset.
	MaximumEventAgeInSeconds *int
	// DestinationConfig routes the finished invocation's outcome to an
	// OnSuccess / OnFailure target. Nil means no destinations configured.
	DestinationConfig *DestinationConfig
	// LastModified is the RFC3339 timestamp of the last Put/Update.
	LastModified string
}

// EphemeralStorage is a function's /tmp size in MB (AWS Lambda EphemeralStorage).
// Real Lambda accepts 512-10240 and defaults to 512 when the client omits it.
type EphemeralStorage struct {
	Size int
}

// FunctionLayer is one layer version imported by a function, echoed back in the
// function configuration's Layers list (AWS Lambda Layer). CodeSize is the layer
// version's deployment-package size.
type FunctionLayer struct {
	ARN      string
	CodeSize int64
}

// AWSFunctionConfig bundles the AWS Lambda-only function settings: VpcConfig,
// DeadLetterConfig, TracingConfig, Architectures, EphemeralStorage and the
// imported Layers. These have no Azure Functions or GCP Cloud Functions
// equivalent, so they are kept off the shared FunctionConfig/FunctionInfo structs
// and applied/read back through an AWS-only optional interface (type-asserted by
// the AWS Lambda server handler), the same way Function URLs are exposed.
type AWSFunctionConfig struct {
	VPCConfig        *VPCConfig
	DeadLetterConfig *DeadLetterConfig
	TracingConfig    *TracingConfig
	// Architectures is the instruction-set list (["x86_64"] or ["arm64"]). Empty
	// means the handler emits the AWS default ["x86_64"].
	Architectures []string
	// EphemeralStorage is the /tmp size; nil means the handler emits the default 512.
	EphemeralStorage *EphemeralStorage
	// Layers is the ordered list of imported layer versions. It is read-only:
	// FunctionConfig.Layers sets it, on create and update.
	Layers []FunctionLayer
}

// FunctionConfig describes a serverless function to create.
type FunctionConfig struct {
	Name        string
	Runtime     string
	Handler     string
	Memory      int // MB
	Timeout     int // seconds
	Role        string
	Description string
	Environment map[string]string
	Tags        map[string]string
	Code        []byte // deployment package (.zip); deployed to a FunctionEngine (if configured) on create/update to run real code
	// Layers is the ordered list of layer version ARNs the function imports
	// (AWS Lambda only). In an update nil keeps the current layers and an empty
	// list removes them.
	Layers []string
	// Framework selects the FunctionEngine invocation contract. "" (default) is
	// the event contract fn(event, context) used by AWS Lambda / Azure
	// Functions; "http" is the functions-framework request/response contract
	// used by GCP Cloud Functions gen1.
	Framework string
	// SourceArchiveURL is the gs:// object the Code came from (GCP gen1 only). A
	// create or an update with an empty one is refused.
	SourceArchiveURL string
	// DropSource says that an update without Code replaces the source (GCP only):
	// the deployed package is removed instead of deployed again.
	DropSource bool
}

// FunctionInfo describes a serverless function.
type FunctionInfo struct {
	Name         string
	ARN          string
	Runtime      string
	Handler      string
	Role         string
	Description  string
	Memory       int
	Timeout      int
	State        string
	Environment  map[string]string
	Tags         map[string]string
	LastModified string
	// CodeSHA256 is the base64-encoded SHA-256 of the deployment package, the
	// value Terraform compares against its locally computed source_code_hash.
	CodeSHA256 string
	// CodeSize is the deployment package size in bytes.
	CodeSize int64
	// Version is the function's published version ("$LATEST" for the mutable
	// current code).
	Version string
	// RevisionID changes on every configuration or code update.
	RevisionID string
	// StateReason / StateReasonCode explain a non-terminal State (AWS Lambda
	// reports "The function is being created." / "Creating" while a new
	// function is Pending). Empty when the function is in its terminal state.
	StateReason     string
	StateReasonCode string
	// LastUpdateStatus is the status of the last create/update: "InProgress"
	// while an update settles, "Successful" once it completes, and empty while
	// a freshly created function is still Pending (AWS first sets it to
	// Successful when creation completes). A backend that does not model the
	// update lifecycle leaves it empty.
	LastUpdateStatus string
	// LastUpdateStatusReason / LastUpdateStatusReasonCode explain a
	// LastUpdateStatus that is not Successful (AWS Lambda reports "The function
	// is being created." / "Creating" while an update is InProgress). Empty
	// otherwise.
	LastUpdateStatusReason     string
	LastUpdateStatusReasonCode string
}

// InvokeInput configures a function invocation.
type InvokeInput struct {
	FunctionName string
	Payload      []byte
	InvokeType   string // "RequestResponse", "Event", or "DryRun"
	// Qualifier selects a published version (a numeric version string) or
	// alias to invoke instead of the mutable $LATEST code. Empty invokes
	// $LATEST, matching the AWS Lambda Invoke Qualifier parameter.
	Qualifier string
}

// HTTPRequest describes the HTTP request behind an invocation of an HTTP
// function, whose body is the InvokeInput payload. A registered handler or a
// FunctionEngine reads it from the invocation's context.
type HTTPRequest struct {
	Method   string              `json:"method"`
	Path     string              `json:"path"`
	RawQuery string              `json:"rawQuery"`
	Headers  map[string][]string `json:"headers"`
}

type httpRequestKey struct{}

// WithHTTPRequest returns ctx carrying req.
func WithHTTPRequest(ctx context.Context, req *HTTPRequest) context.Context {
	return context.WithValue(ctx, httpRequestKey{}, req)
}

// HTTPRequestFrom returns the HTTP request of an invocation, if it came over
// HTTP.
func HTTPRequestFrom(ctx context.Context) (*HTTPRequest, bool) {
	req, ok := ctx.Value(httpRequestKey{}).(*HTTPRequest)

	return req, ok
}

// InvokeOutput is the result of a function invocation.
type InvokeOutput struct {
	StatusCode int
	Payload    []byte
	Error      string
	// ErrorType is the raised exception's type (e.g. "ValueError") when the
	// function ran on a real engine and failed. Lambda reports it as the
	// errorType of the error payload.
	ErrorType string
	// ExecutedVersion is the version that actually ran: the alias's target
	// version when Qualifier names an alias, the Qualifier itself when it
	// names a version, or "$LATEST" for an unqualified invoke. Mirrors the
	// AWS Lambda Invoke ExecutedVersion response field.
	ExecutedVersion string
	// Logs is the stdout/stderr the invocation produced on the real-engine
	// path (empty for stub/handler invocations). It is surfaced to the log
	// service (CloudWatch Logs / Cloud Logging / Log Analytics) rather than
	// returned on the wire.
	Logs string
	// LogTail is the tail (at most the last 4 KB) of the invocation's
	// execution log, i.e. the START/END/REPORT lines plus any captured output
	// in plain text. AWS returns it base64-encoded in X-Amz-Log-Result when the
	// caller asks for LogType=Tail. Empty when the backend does not render an
	// execution log.
	LogTail string
}

// HandlerFunc is a function handler that processes invocations.
type HandlerFunc func(ctx context.Context, payload []byte) ([]byte, error)

// EventSourceMappingConfig describes an event source mapping to create.
type EventSourceMappingConfig struct {
	EventSourceArn   string
	FunctionName     string
	BatchSize        int
	Enabled          bool
	StartingPosition string // "LATEST", "TRIM_HORIZON"
}

// EventSourceMappingInfo describes an event source mapping.
type EventSourceMappingInfo struct {
	UUID           string
	EventSourceArn string
	FunctionName   string
	// FunctionArn is the full ARN of the target function, resolved at create
	// time. The Lambda wire protocol returns the ARN, not the bare name.
	FunctionArn      string
	BatchSize        int
	Enabled          bool
	StartingPosition string
	State            string // "Enabled", "Disabled", "Creating", "Deleting"
	CreatedAt        string
}

// Serverless is the interface that serverless provider implementations must satisfy.
//
//cloudemu:primary
type Serverless interface {
	CreateFunction(ctx context.Context, config FunctionConfig) (*FunctionInfo, error)
	DeleteFunction(ctx context.Context, name string) error
	GetFunction(ctx context.Context, name string) (*FunctionInfo, error)
	ListFunctions(ctx context.Context) ([]FunctionInfo, error)
	UpdateFunction(ctx context.Context, name string, config FunctionConfig) (*FunctionInfo, error)
	Invoke(ctx context.Context, input InvokeInput) (*InvokeOutput, error)
	RegisterHandler(name string, handler HandlerFunc)

	// Versions
	PublishVersion(ctx context.Context, functionName, description string) (*FunctionVersion, error)
	ListVersions(ctx context.Context, functionName string) ([]FunctionVersion, error)

	// Aliases
	CreateAlias(ctx context.Context, config AliasConfig) (*Alias, error)
	UpdateAlias(ctx context.Context, config AliasConfig) (*Alias, error)
	DeleteAlias(ctx context.Context, functionName, aliasName string) error
	GetAlias(ctx context.Context, functionName, aliasName string) (*Alias, error)
	ListAliases(ctx context.Context, functionName string) ([]Alias, error)

	// Layers
	PublishLayerVersion(ctx context.Context, config LayerConfig) (*LayerVersion, error)
	GetLayerVersion(ctx context.Context, name string, version int) (*LayerVersion, error)
	ListLayerVersions(ctx context.Context, name string) ([]LayerVersion, error)
	DeleteLayerVersion(ctx context.Context, name string, version int) error
	ListLayers(ctx context.Context) ([]LayerVersion, error)

	// Concurrency
	PutFunctionConcurrency(ctx context.Context, config ConcurrencyConfig) error
	GetFunctionConcurrency(ctx context.Context, functionName string) (*ConcurrencyConfig, error)
	DeleteFunctionConcurrency(ctx context.Context, functionName string) error

	// Event Source Mappings
	CreateEventSourceMapping(ctx context.Context, config EventSourceMappingConfig) (*EventSourceMappingInfo, error)
	DeleteEventSourceMapping(ctx context.Context, uuid string) error
	GetEventSourceMapping(ctx context.Context, uuid string) (*EventSourceMappingInfo, error)
	ListEventSourceMappings(ctx context.Context, functionName string) ([]EventSourceMappingInfo, error)
	UpdateEventSourceMapping(ctx context.Context, uuid string, config EventSourceMappingConfig) (*EventSourceMappingInfo, error)
}

// CodeSigningConfig is an AWS Lambda code signing configuration
// (CreateCodeSigningConfig): the signing profiles trusted to sign a function's
// deployment package and the action taken when validation fails. It has no
// Azure Functions or GCP Cloud Functions equivalent, so, like
// EventInvokeConfig, it is managed through an AWS-only optional interface
// rather than the portable Serverless interface.
type CodeSigningConfig struct {
	// ID is the "csc-" prefixed identifier; ARN embeds it.
	ID          string
	ARN         string
	Description string
	// SigningProfileVersionARNs is AllowedPublishers.SigningProfileVersionArns.
	SigningProfileVersionARNs []string
	// UntrustedArtifactOnDeployment is the CodeSigningPolicies action, "Warn"
	// (the AWS default) or "Enforce".
	UntrustedArtifactOnDeployment string
	// LastModified is the ISO 8601 timestamp of the last create/update.
	LastModified string
	Tags         map[string]string
}

// CodeSigningConfigUpdate carries the optional fields of an
// UpdateCodeSigningConfig request; a nil field is left unchanged.
type CodeSigningConfigUpdate struct {
	Description                   *string
	SigningProfileVersionARNs     []string
	UntrustedArtifactOnDeployment *string
}

// AccountSettings is the AWS Lambda GetAccountSettings result: the account's
// limits and current usage in a Region. All sizes are in bytes.
type AccountSettings struct {
	TotalCodeSizeLimit             int64
	CodeSizeUnzipped               int64
	CodeSizeZipped                 int64
	ConcurrentExecutions           int
	UnreservedConcurrentExecutions int
	FunctionCount                  int64
	TotalCodeSizeUsed              int64
}
