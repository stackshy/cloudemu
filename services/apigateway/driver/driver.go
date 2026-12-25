// Package driver defines the API Gateway service contract: the REST API (v1)
// control-plane model (RestApi -> Resource tree -> Method -> Integration ->
// Deployment -> Stage) plus the data-plane routing entry point InvokeRoute,
// which resolves a request's method+path against a deployed stage and, for a
// Lambda proxy integration, invokes the target function and returns its mapped
// HTTP response.
//
// Only AWS implements this driver today (Amazon API Gateway); the interface is
// shaped to the AWS REST API v1 protocol.
package driver

import "context"

// Integration types. AWS_PROXY (Lambda proxy) is the fully-wired path: the
// whole request is passed to the function as a proxy event and the function's
// {statusCode,headers,body} response is returned verbatim.
const (
	IntegrationAWSProxy  = "AWS_PROXY"
	IntegrationAWS       = "AWS"
	IntegrationHTTP      = "HTTP"
	IntegrationHTTPProxy = "HTTP_PROXY"
	IntegrationMock      = "MOCK"
)

// MethodANY is the catch-all HTTP method a Method/Integration can be defined
// under; it matches any request method when no method-specific entry exists.
const MethodANY = "ANY"

// RestAPI is an API Gateway REST API (v1) control-plane object.
type RestAPI struct {
	ID                         string
	Name                       string
	Description                string
	Version                    string
	CreatedDate                int64 // unix seconds
	RootResourceID             string
	APIKeySource               string
	Tags                       map[string]string
	BinaryMediaTypes           []string
	EndpointConfigurationTypes []string
	DisableExecuteAPIEndpoint  bool
	// MinimumCompressionSize is nil when unset (compression disabled); a non-nil
	// value in [0,10485760] enables payload compression above that byte size.
	MinimumCompressionSize *int
	Policy                 string
}

// PatchOperation is one entry of an AWS API Gateway update request's
// patchOperations array (a JSON Patch operation). Op is "replace", "add",
// "remove" or "copy"; Path is a "/"-rooted pointer to the target field
// (e.g. "/name", "/variables/env"); Value carries the new value (always a
// string on the wire, even for bool/int fields). From is the source pointer
// for a "copy" op.
type PatchOperation struct {
	Op    string
	Path  string
	Value string
	From  string
}

// Resource is a node in a REST API's path tree. Path is the fully-resolved
// path from the root (e.g. "/pets/{petId}"); PathPart is this node's own
// segment (e.g. "{petId}"). Methods maps an HTTP method (or "ANY") to its
// Method definition.
type Resource struct {
	ID        string
	RestAPIID string
	ParentID  string
	PathPart  string
	Path      string
	Methods   map[string]*Method
}

// Method is an HTTP method configured on a Resource, optionally wired to an
// Integration. RequestParameters maps a method.request.{location}.{name}
// expression to whether it is required; RequestModels maps a content type to
// a model name. MethodResponses is keyed by status code.
type Method struct {
	HTTPMethod        string
	AuthorizationType string
	APIKeyRequired    bool
	OperationName     string
	RequestParameters map[string]bool
	RequestModels     map[string]string
	MethodResponses   map[string]*MethodResponse
	Integration       *Integration
	// AuthorizerID names the authorizer a CUSTOM or COGNITO_USER_POOLS method
	// uses; RequestValidatorID names its request validator;
	// AuthorizationScopes are the scopes a Cognito access token needs.
	AuthorizerID        string
	RequestValidatorID  string
	AuthorizationScopes []string
}

// MethodResponse declares a status code a method can return, the response
// headers it may carry (method.response.header.{name} -> required) and the
// models of its body per content type.
type MethodResponse struct {
	StatusCode         string
	ResponseParameters map[string]bool
	ResponseModels     map[string]string
}

// IntegrationResponse maps a backend response to a method response.
// SelectionPattern is a regular expression matched against the backend status
// code (HTTP and MOCK) or Lambda error message; the response with an empty
// pattern is the default. ResponseParameters maps
// method.response.header.{name} to a source expression and ResponseTemplates
// maps a content type to a VTL template.
type IntegrationResponse struct {
	StatusCode         string
	SelectionPattern   string
	ResponseParameters map[string]string
	ResponseTemplates  map[string]string
	ContentHandling    string
}

// Integration passthrough behaviors.
const (
	PassthroughWhenNoMatch     = "WHEN_NO_MATCH"
	PassthroughWhenNoTemplates = "WHEN_NO_TEMPLATES"
	PassthroughNever           = "NEVER"
)

// Integration is the backend a Method forwards to. For AWS_PROXY/AWS the URI is
// the Lambda invocation ARN
// (arn:aws:apigateway:<region>:lambda:path/2015-03-31/functions/<function-arn>/invocations).
//
// RequestParameters maps integration.request.{location}.{name} to a source
// expression and RequestTemplates maps a content type to a VTL template.
// IntegrationResponses is keyed by status code.
type Integration struct {
	Type                  string
	IntegrationHTTPMethod string
	URI                   string
	PassthroughBehavior   string
	TimeoutInMillis       int
	Credentials           string
	RequestParameters     map[string]string
	RequestTemplates      map[string]string
	ContentHandling       string
	CacheNamespace        string
	CacheKeyParameters    []string
	IntegrationResponses  map[string]*IntegrationResponse
	// ConnectionType is INTERNET (default) or VPC_LINK; ConnectionID is the VPC
	// link a VPC_LINK integration goes through.
	ConnectionType string
	ConnectionID   string
}

// Deployment is a point-in-time snapshot of a REST API published to a stage.
// The resource tree captured at CreateDeployment time is what every stage
// pointing at the deployment serves. APISummary is that tree's
// path -> method -> summary view, filled by GetDeployment only.
type Deployment struct {
	ID          string
	RestAPIID   string
	Description string
	CreatedDate int64
	APISummary  map[string]map[string]MethodSnapshot
}

// MethodSnapshot is one method's entry in a deployment's APISummary.
type MethodSnapshot struct {
	AuthorizationType string
	APIKeyRequired    bool
}

// Stage is a named, addressable deployment of a REST API (e.g. "prod").
type Stage struct {
	StageName    string
	RestAPIID    string
	DeploymentID string
	Description  string
	CreatedDate  int64
	Variables    map[string]string
	// ClientCertificateID is the client certificate the stage presents to HTTP
	// backends; empty when none is attached.
	ClientCertificateID string
	// DocumentationVersion is the documentation snapshot associated with the
	// stage; empty when none is.
	DocumentationVersion string
	Tags                 map[string]string
	TracingEnabled       bool
	CacheClusterEnabled  bool
	CacheClusterSize     string
	// AccessLogSettings sends one access log line per request to a CloudWatch
	// Logs group; MethodSettings is keyed "resourcePath/HTTPMETHOD" ("*/*" for
	// every method) and drives execution logging and per-method metrics.
	AccessLogSettings *AccessLogSettings
	MethodSettings    map[string]*MethodSetting
}

// AccessLogSettings configures stage access logging.
type AccessLogSettings struct {
	DestinationARN string
	Format         string
}

// Execution log levels of a MethodSetting.
const (
	LogLevelOff   = "OFF"
	LogLevelError = "ERROR"
	LogLevelInfo  = "INFO"
)

// MethodSetting holds the stage settings of one method (or "*/*").
type MethodSetting struct {
	MetricsEnabled       bool
	LoggingLevel         string
	DataTraceEnabled     bool
	ThrottlingBurstLimit int
	ThrottlingRateLimit  float64
	CachingEnabled       bool
	CacheTTLInSeconds    int
}

// CreateRestAPIInput carries the fields CreateRestApi accepts.
type CreateRestAPIInput struct {
	Name                       string
	Description                string
	Version                    string
	APIKeySource               string
	Tags                       map[string]string
	BinaryMediaTypes           []string
	EndpointConfigurationTypes []string
	DisableExecuteAPIEndpoint  bool
	MinimumCompressionSize     *int
	Policy                     string
}

// PutMethodInput carries the fields PutMethod accepts.
type PutMethodInput struct {
	AuthorizationType   string
	APIKeyRequired      bool
	OperationName       string
	RequestParameters   map[string]bool
	RequestModels       map[string]string
	AuthorizerID        string
	RequestValidatorID  string
	AuthorizationScopes []string
}

// PutMethodResponseInput carries the fields PutMethodResponse accepts.
type PutMethodResponseInput struct {
	ResponseParameters map[string]bool
	ResponseModels     map[string]string
}

// PutIntegrationResponseInput carries the fields PutIntegrationResponse
// accepts.
type PutIntegrationResponseInput struct {
	SelectionPattern   string
	ResponseParameters map[string]string
	ResponseTemplates  map[string]string
	ContentHandling    string
}

// PutIntegrationInput carries the fields PutIntegration accepts. TimeoutInMillis
// of 0 selects the AWS default (29000ms); a non-zero value is stored verbatim.
// An empty CacheNamespace defaults to the resource id.
type PutIntegrationInput struct {
	Type                  string
	IntegrationHTTPMethod string
	URI                   string
	PassthroughBehavior   string
	TimeoutInMillis       int
	Credentials           string
	RequestParameters     map[string]string
	RequestTemplates      map[string]string
	ContentHandling       string
	CacheNamespace        string
	CacheKeyParameters    []string
	ConnectionType        string
	ConnectionID          string
}

// CreateDeploymentInput carries the fields CreateDeployment accepts. A non-empty
// StageName auto-creates (or re-points) that stage to the new deployment, exactly
// as the real CreateDeployment does. StageDescription applies when the stage is
// created; Variables are merged into the stage's variables.
type CreateDeploymentInput struct {
	StageName        string
	StageDescription string
	Description      string
	Variables        map[string]string
}

// CreateStageInput carries the fields CreateStage accepts.
type CreateStageInput struct {
	StageName            string
	DeploymentID         string
	Description          string
	Variables            map[string]string
	DocumentationVersion string
	Tags                 map[string]string
	TracingEnabled       bool
	CacheClusterEnabled  bool
	CacheClusterSize     string
}

// ProxyRequest is a data-plane request to route through a deployed stage.
type ProxyRequest struct {
	RestAPIID         string
	StageName         string
	HTTPMethod        string
	Path              string // resource path relative to the stage, leading "/"
	Headers           map[string]string
	MultiValueHeaders map[string][]string
	Query             map[string]string
	MultiValueQuery   map[string][]string
	Body              string
	IsBase64Encoded   bool
	SourceIP          string
	Host              string
	Protocol          string

	// AuthFailure, when set, is why the server refused the caller of an AWS_IAM
	// method; the API's gateway response for it is returned.
	AuthFailure *AuthFailure
}

// AuthFailure is a refused AWS_IAM invocation: the SigV4 or IAM error code and
// its message.
type AuthFailure struct {
	Code    string
	Message string
}

// ProxyResponse is the HTTP response produced by routing a ProxyRequest,
// mapped from the Lambda proxy integration's {statusCode,headers,body} output.
type ProxyResponse struct {
	StatusCode        int
	Headers           map[string]string
	MultiValueHeaders map[string][]string
	Body              string
	IsBase64Encoded   bool
}

// Documentation part location types (DocumentationPartLocation.type).
const (
	DocTypeAPI            = "API"
	DocTypeAuthorizer     = "AUTHORIZER"
	DocTypeModel          = "MODEL"
	DocTypeResource       = "RESOURCE"
	DocTypeMethod         = "METHOD"
	DocTypePathParameter  = "PATH_PARAMETER"
	DocTypeQueryParameter = "QUERY_PARAMETER"
	DocTypeRequestHeader  = "REQUEST_HEADER"
	DocTypeRequestBody    = "REQUEST_BODY"
	DocTypeResponse       = "RESPONSE"
	DocTypeResponseHeader = "RESPONSE_HEADER"
	DocTypeResponseBody   = "RESPONSE_BODY"
)

// ClientCertificate is an API Gateway generated, self-signed client
// certificate. PEMEncodedCertificate holds only the public certificate.
type ClientCertificate struct {
	ID                    string
	Description           string
	PEMEncodedCertificate string
	CreatedDate           int64 // unix seconds
	ExpirationDate        int64 // unix seconds
	Tags                  map[string]string
}

// GenerateClientCertificateInput carries the fields GenerateClientCertificate
// accepts.
type GenerateClientCertificateInput struct {
	Description string
	Tags        map[string]string
}

// PageInput is the position/limit pair every paged Get* collection takes. A
// zero Limit selects the AWS default of 25.
type PageInput struct {
	Position string
	Limit    int
}

// ClientCertificatePage is one page of GetClientCertificates. Position is empty
// on the last page.
type ClientCertificatePage struct {
	Items    []ClientCertificate
	Position string
}

// DocumentationPartLocation identifies the API entity a documentation part
// describes. Fields that do not apply to Type are empty.
type DocumentationPartLocation struct {
	Type       string
	Path       string
	Method     string
	StatusCode string
	Name       string
}

// DocumentationPart is one documentation entry of a REST API. Properties is
// the JSON content map encoded as a string.
type DocumentationPart struct {
	ID         string
	Location   DocumentationPartLocation
	Properties string
}

// CreateDocumentationPartInput carries the fields CreateDocumentationPart
// accepts.
type CreateDocumentationPartInput struct {
	Location   DocumentationPartLocation
	Properties string
}

// GetDocumentationPartsInput carries the GetDocumentationParts filters.
// NameQuery matches location names containing it; LocationStatus is
// DOCUMENTED or UNDOCUMENTED.
type GetDocumentationPartsInput struct {
	Type           string
	Path           string
	NameQuery      string
	LocationStatus string
	PageInput
}

// DocumentationPartPage is one page of GetDocumentationParts.
type DocumentationPartPage struct {
	Items    []DocumentationPart
	Position string
}

// ImportDocumentationPartsInput carries an ImportDocumentationParts request.
// Body is an OpenAPI/Swagger document (JSON or YAML) whose
// x-amazon-apigateway-documentation extension lists the parts. Mode is merge
// (the default) or overwrite.
type ImportDocumentationPartsInput struct {
	Mode           string
	FailOnWarnings bool
	Body           []byte
}

// DocumentationPartIDs is the ImportDocumentationParts result.
type DocumentationPartIDs struct {
	IDs      []string
	Warnings []string
}

// DocumentationVersion is a named snapshot of a REST API's documentation
// parts.
type DocumentationVersion struct {
	Version     string
	Description string
	CreatedDate int64
}

// CreateDocumentationVersionInput carries the fields CreateDocumentationVersion
// accepts. A non-empty StageName associates the new version with that stage.
type CreateDocumentationVersionInput struct {
	Version     string
	StageName   string
	Description string
}

// DocumentationVersionPage is one page of GetDocumentationVersions.
type DocumentationVersionPage struct {
	Items    []DocumentationVersion
	Position string
}

// ThrottleSettings is the account-level request rate and burst limit.
type ThrottleSettings struct {
	BurstLimit int
	RateLimit  float64
}

// Account is the per-region API Gateway account settings resource.
type Account struct {
	CloudWatchRoleARN string
	Throttle          ThrottleSettings
	Features          []string
	APIKeyVersion     string
}

// APIGateway is the interface an API Gateway provider implements: the REST API
// v1 control plane plus the InvokeRoute data-plane entry point.
//
//cloudemu:primary
type APIGateway interface {
	CreateRestAPI(ctx context.Context, in *CreateRestAPIInput) (*RestAPI, error)
	GetRestAPIs(ctx context.Context) ([]RestAPI, error)
	GetRestAPI(ctx context.Context, id string) (*RestAPI, error)
	// UpdateRestAPI applies a patchOperations document to a REST API and returns
	// the updated object, matching the real UpdateRestApi.
	UpdateRestAPI(ctx context.Context, id string, ops []PatchOperation) (*RestAPI, error)
	DeleteRestAPI(ctx context.Context, id string) error

	CreateResource(ctx context.Context, restAPIID, parentID, pathPart string) (*Resource, error)
	GetResources(ctx context.Context, restAPIID string) ([]Resource, error)
	GetResource(ctx context.Context, restAPIID, resourceID string) (*Resource, error)
	// UpdateResource applies a patchOperations document to a resource (rename via
	// /pathPart, move via /parentId), recomputing the affected subtree paths.
	UpdateResource(ctx context.Context, restAPIID, resourceID string, ops []PatchOperation) (*Resource, error)
	// DeleteResource removes a resource and its whole descendant subtree, as
	// real API Gateway does. Deleting the API's root resource is rejected.
	DeleteResource(ctx context.Context, restAPIID, resourceID string) error

	PutMethod(ctx context.Context, restAPIID, resourceID, httpMethod string, in PutMethodInput) (*Method, error)
	GetMethod(ctx context.Context, restAPIID, resourceID, httpMethod string) (*Method, error)
	// UpdateMethod applies a patchOperations document to a method.
	UpdateMethod(ctx context.Context, restAPIID, resourceID, httpMethod string, ops []PatchOperation) (*Method, error)
	DeleteMethod(ctx context.Context, restAPIID, resourceID, httpMethod string) error

	PutIntegration(ctx context.Context, restAPIID, resourceID, httpMethod string, in PutIntegrationInput) (*Integration, error)
	GetIntegration(ctx context.Context, restAPIID, resourceID, httpMethod string) (*Integration, error)
	// UpdateIntegration applies a patchOperations document to an integration.
	UpdateIntegration(ctx context.Context, restAPIID, resourceID, httpMethod string, ops []PatchOperation) (*Integration, error)
	DeleteIntegration(ctx context.Context, restAPIID, resourceID, httpMethod string) error

	// PutMethodResponse declares a status code on a method. It fails when the
	// status code is already declared.
	PutMethodResponse(
		ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string, in PutMethodResponseInput,
	) (*MethodResponse, error)
	GetMethodResponse(ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string) (*MethodResponse, error)
	// UpdateMethodResponse applies a patchOperations document
	// (/responseParameters/{name}, /responseModels/{contentType}).
	UpdateMethodResponse(
		ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string, ops []PatchOperation,
	) (*MethodResponse, error)
	DeleteMethodResponse(ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string) error

	// PutIntegrationResponse creates or replaces an integration response. The
	// method must declare a method response with the same status code.
	PutIntegrationResponse(
		ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string, in PutIntegrationResponseInput,
	) (*IntegrationResponse, error)
	GetIntegrationResponse(
		ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string,
	) (*IntegrationResponse, error)
	// UpdateIntegrationResponse applies a patchOperations document
	// (/selectionPattern, /contentHandling, /responseTemplates/{contentType},
	// /responseParameters/{name}).
	UpdateIntegrationResponse(
		ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string, ops []PatchOperation,
	) (*IntegrationResponse, error)
	DeleteIntegrationResponse(ctx context.Context, restAPIID, resourceID, httpMethod, statusCode string) error

	CreateDeployment(ctx context.Context, restAPIID string, in CreateDeploymentInput) (*Deployment, error)
	GetDeployments(ctx context.Context, restAPIID string) ([]Deployment, error)
	GetDeployment(ctx context.Context, restAPIID, deploymentID string) (*Deployment, error)
	// UpdateDeployment applies a patchOperations document to a deployment
	// (only /description is mutable).
	UpdateDeployment(ctx context.Context, restAPIID, deploymentID string, ops []PatchOperation) (*Deployment, error)
	// DeleteDeployment removes a deployment. It fails with a FailedPrecondition
	// error when a stage still points at it, matching real API Gateway (a
	// deployment referenced by a stage must have that stage moved or deleted
	// first).
	DeleteDeployment(ctx context.Context, restAPIID, deploymentID string) error

	CreateStage(ctx context.Context, restAPIID string, in CreateStageInput) (*Stage, error)
	GetStages(ctx context.Context, restAPIID string) ([]Stage, error)
	GetStage(ctx context.Context, restAPIID, stageName string) (*Stage, error)
	// UpdateStage applies a patchOperations document to a stage (/description,
	// /variables/<key> add|replace|remove, /deploymentId).
	UpdateStage(ctx context.Context, restAPIID, stageName string, ops []PatchOperation) (*Stage, error)
	DeleteStage(ctx context.Context, restAPIID, stageName string) error

	// GenerateClientCertificate creates a self-signed client certificate valid
	// for 365 days.
	GenerateClientCertificate(ctx context.Context, in GenerateClientCertificateInput) (*ClientCertificate, error)
	GetClientCertificate(ctx context.Context, id string) (*ClientCertificate, error)
	GetClientCertificates(ctx context.Context, page PageInput) (*ClientCertificatePage, error)
	// UpdateClientCertificate applies a patchOperations document (only
	// /description is mutable).
	UpdateClientCertificate(ctx context.Context, id string, ops []PatchOperation) (*ClientCertificate, error)
	// DeleteClientCertificate removes a certificate. It fails while a stage
	// still references it.
	DeleteClientCertificate(ctx context.Context, id string) error

	CreateDocumentationPart(ctx context.Context, restAPIID string, in *CreateDocumentationPartInput) (*DocumentationPart, error)
	GetDocumentationPart(ctx context.Context, restAPIID, partID string) (*DocumentationPart, error)
	GetDocumentationParts(ctx context.Context, restAPIID string, in *GetDocumentationPartsInput) (*DocumentationPartPage, error)
	// UpdateDocumentationPart applies a patchOperations document (only
	// /properties is mutable).
	UpdateDocumentationPart(ctx context.Context, restAPIID, partID string, ops []PatchOperation) (*DocumentationPart, error)
	DeleteDocumentationPart(ctx context.Context, restAPIID, partID string) error
	ImportDocumentationParts(ctx context.Context, restAPIID string, in ImportDocumentationPartsInput) (*DocumentationPartIDs, error)

	// CreateDocumentationVersion snapshots the API's current documentation
	// parts under a version name.
	CreateDocumentationVersion(ctx context.Context, restAPIID string, in CreateDocumentationVersionInput) (*DocumentationVersion, error)
	GetDocumentationVersion(ctx context.Context, restAPIID, version string) (*DocumentationVersion, error)
	GetDocumentationVersions(ctx context.Context, restAPIID string, page PageInput) (*DocumentationVersionPage, error)
	// UpdateDocumentationVersion applies a patchOperations document (only
	// /description is mutable).
	UpdateDocumentationVersion(ctx context.Context, restAPIID, version string, ops []PatchOperation) (*DocumentationVersion, error)
	// DeleteDocumentationVersion removes a version. It fails while a stage
	// still references it.
	DeleteDocumentationVersion(ctx context.Context, restAPIID, version string) error

	GetAccount(ctx context.Context) (*Account, error)
	// UpdateAccount applies a patchOperations document (/cloudwatchRoleArn
	// replace or remove, /features add or remove).
	UpdateAccount(ctx context.Context, ops []PatchOperation) (*Account, error)

	// TagResource, UntagResource and GetTags manage tags on a REST API or client
	// certificate addressed by its ARN.
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
	GetTags(ctx context.Context, arn string) (map[string]string, error)

	// InvokeRoute routes req through the tree its stage's deployment captured.
	// It resolves req.HTTPMethod+req.Path ({proxy+} greedy paths and {param}
	// placeholders supported). An AWS_PROXY/AWS Lambda integration invokes the
	// target function and returns its mapped HTTP response; a MOCK integration
	// renders its request template, selects an integration response and
	// renders that response's mapping template.
	InvokeRoute(ctx context.Context, req *ProxyRequest) (*ProxyResponse, error)
}
