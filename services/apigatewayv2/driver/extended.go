package driver

import "context"

// VPC link statuses.
const (
	VpcLinkPending   = "PENDING"
	VpcLinkAvailable = "AVAILABLE"
	VpcLinkDeleting  = "DELETING"
	VpcLinkFailed    = "FAILED"
	VpcLinkInactive  = "INACTIVE"
)

// Connection types of an Integration.
const (
	ConnectionInternet = "INTERNET"
	ConnectionVpcLink  = "VPC_LINK"
)

// VpcLink is an account and region level link from API Gateway to resources in
// a VPC; HTTP API integrations reference it through ConnectionID.
type VpcLink struct {
	VpcLinkID        string
	Name             string
	SecurityGroupIDs []string
	SubnetIDs        []string
	Tags             map[string]string
	CreatedDate      int64 // unix seconds
	VpcLinkStatus    string
	VpcLinkStatusMsg string
	VpcLinkVersion   string
}

// CreateVpcLinkInput carries the fields CreateVpcLink accepts.
type CreateVpcLinkInput struct {
	Name             string
	SecurityGroupIDs []string
	SubnetIDs        []string
	Tags             map[string]string
}

// UpdateVpcLinkInput carries the mutable fields UpdateVpcLink accepts.
type UpdateVpcLinkInput struct {
	Name *string
}

// VpcLinks is the VPC link sub-API of API Gateway v2.
type VpcLinks interface {
	CreateVpcLink(ctx context.Context, in *CreateVpcLinkInput) (*VpcLink, error)
	GetVpcLink(ctx context.Context, vpcLinkID string) (*VpcLink, error)
	GetVpcLinks(ctx context.Context, page *PageInput) ([]VpcLink, string, error)
	UpdateVpcLink(ctx context.Context, vpcLinkID string, in *UpdateVpcLinkInput) (*VpcLink, error)
	DeleteVpcLink(ctx context.Context, vpcLinkID string) error
}

// AccessLogSettings is a stage's access logging destination and line format.
type AccessLogSettings struct {
	DestinationARN string
	Format         string
}

// TLSConfig is the TLS configuration of a private integration.
type TLSConfig struct {
	ServerNameToVerify string
}

// ParamConstraint is the value of a route request/response parameter entry.
type ParamConstraint struct {
	Required bool
}

// DomainNameConfiguration is one endpoint configuration of a custom domain.
type DomainNameConfiguration struct {
	APIGatewayDomainName             string
	CertificateARN                   string
	CertificateName                  string
	CertificateUploadDate            int64 // unix seconds
	DomainNameStatus                 string
	DomainNameStatusMessage          string
	EndpointType                     string
	HostedZoneID                     string
	IPAddressType                    string
	OwnershipVerificationCertificate string
	SecurityPolicy                   string
}

// MutualTLSAuthentication is the mutual TLS configuration of a custom domain.
type MutualTLSAuthentication struct {
	TruststoreURI      string
	TruststoreVersion  string
	TruststoreWarnings []string
}

// DomainName is a custom domain name.
type DomainName struct {
	DomainName                    string
	DomainNameARN                 string
	APIMappingSelectionExpression string
	Configurations                []DomainNameConfiguration
	MutualTLS                     *MutualTLSAuthentication
	RoutingMode                   string
	Tags                          map[string]string
}

// CreateDomainNameInput carries the fields CreateDomainName accepts.
type CreateDomainNameInput struct {
	DomainName     string
	Configurations []DomainNameConfiguration
	MutualTLS      *MutualTLSAuthentication
	RoutingMode    string
	Tags           map[string]string
}

// UpdateDomainNameInput carries the mutable fields UpdateDomainName accepts.
type UpdateDomainNameInput struct {
	Configurations []DomainNameConfiguration
	MutualTLS      *MutualTLSAuthentication
	RoutingMode    *string
}

// APIMapping maps a custom domain (and base path) to an API stage.
type APIMapping struct {
	APIMappingID  string
	APIID         string
	APIMappingKey string
	Stage         string
}

// CreateAPIMappingInput carries the fields CreateApiMapping accepts.
type CreateAPIMappingInput struct {
	APIID         string
	Stage         string
	APIMappingKey string
}

// UpdateAPIMappingInput carries the mutable fields UpdateApiMapping accepts.
type UpdateAPIMappingInput struct {
	APIID         *string
	Stage         *string
	APIMappingKey *string
}

// DomainNames is the custom domain name and API mapping sub-API.
type DomainNames interface {
	CreateDomainName(ctx context.Context, in *CreateDomainNameInput) (*DomainName, error)
	GetDomainName(ctx context.Context, name string) (*DomainName, error)
	GetDomainNames(ctx context.Context, page *PageInput) ([]DomainName, string, error)
	UpdateDomainName(ctx context.Context, name string, in *UpdateDomainNameInput) (*DomainName, error)
	DeleteDomainName(ctx context.Context, name string) error

	CreateAPIMapping(ctx context.Context, domain string, in *CreateAPIMappingInput) (*APIMapping, error)
	GetAPIMapping(ctx context.Context, domain, mappingID string) (*APIMapping, error)
	GetAPIMappings(ctx context.Context, domain string, page *PageInput) ([]APIMapping, string, error)
	UpdateAPIMapping(ctx context.Context, domain, mappingID string, in *UpdateAPIMappingInput) (*APIMapping, error)
	DeleteAPIMapping(ctx context.Context, domain, mappingID string) error
}

// DomainResolver maps a request Host and path to the API stage a custom domain
// routes it to. rest is the request path left after the mapping key.
type DomainResolver interface {
	ResolveDomain(host, path string) (apiID, stage, rest string, ok bool)
	// HasDomain reports whether host is a registered custom domain.
	HasDomain(host string) bool
}

// RouteResponse is a response of a WebSocket route.
type RouteResponse struct {
	RouteResponseID          string
	RouteResponseKey         string
	ModelSelectionExpression string
	ResponseModels           map[string]string
	ResponseParameters       map[string]ParamConstraint
}

// CreateRouteResponseInput carries the fields CreateRouteResponse accepts.
type CreateRouteResponseInput struct {
	RouteResponseKey         string
	ModelSelectionExpression string
	ResponseModels           map[string]string
	ResponseParameters       map[string]ParamConstraint
}

// UpdateRouteResponseInput carries the mutable fields UpdateRouteResponse
// accepts; nil leaves a field unchanged.
type UpdateRouteResponseInput struct {
	RouteResponseKey         *string
	ModelSelectionExpression *string
	ResponseModels           map[string]string
	ResponseParameters       map[string]ParamConstraint
}

// IntegrationResponse is a response of a WebSocket integration.
type IntegrationResponse struct {
	IntegrationResponseID       string
	IntegrationResponseKey      string
	ContentHandlingStrategy     string
	ResponseParameters          map[string]string
	ResponseTemplates           map[string]string
	TemplateSelectionExpression string
}

// CreateIntegrationResponseInput carries the fields CreateIntegrationResponse accepts.
type CreateIntegrationResponseInput struct {
	IntegrationResponseKey      string
	ContentHandlingStrategy     string
	ResponseParameters          map[string]string
	ResponseTemplates           map[string]string
	TemplateSelectionExpression string
}

// UpdateIntegrationResponseInput carries the mutable fields
// UpdateIntegrationResponse accepts; nil leaves a field unchanged.
type UpdateIntegrationResponseInput struct {
	IntegrationResponseKey      *string
	ContentHandlingStrategy     *string
	ResponseParameters          map[string]string
	ResponseTemplates           map[string]string
	TemplateSelectionExpression *string
}

// Responses is the route response and integration response sub-API.
type Responses interface {
	CreateRouteResponse(ctx context.Context, apiID, routeID string, in *CreateRouteResponseInput) (*RouteResponse, error)
	GetRouteResponse(ctx context.Context, apiID, routeID, id string) (*RouteResponse, error)
	GetRouteResponses(ctx context.Context, apiID, routeID string, page *PageInput) ([]RouteResponse, string, error)
	UpdateRouteResponse(
		ctx context.Context, apiID, routeID, id string, in *UpdateRouteResponseInput,
	) (*RouteResponse, error)
	DeleteRouteResponse(ctx context.Context, apiID, routeID, id string) error

	CreateIntegrationResponse(
		ctx context.Context, apiID, integrationID string, in *CreateIntegrationResponseInput,
	) (*IntegrationResponse, error)
	GetIntegrationResponse(ctx context.Context, apiID, integrationID, id string) (*IntegrationResponse, error)
	GetIntegrationResponses(ctx context.Context, apiID, integrationID string, page *PageInput) ([]IntegrationResponse, string, error)
	UpdateIntegrationResponse(
		ctx context.Context, apiID, integrationID, id string, in *UpdateIntegrationResponseInput,
	) (*IntegrationResponse, error)
	DeleteIntegrationResponse(ctx context.Context, apiID, integrationID, id string) error
}

// Model is a JSON schema model of a WebSocket API.
type Model struct {
	ModelID     string
	Name        string
	ContentType string
	Description string
	Schema      string
}

// CreateModelInput carries the fields CreateModel accepts.
type CreateModelInput struct {
	Name        string
	ContentType string
	Description string
	Schema      string
}

// UpdateModelInput carries the mutable fields UpdateModel accepts.
type UpdateModelInput struct {
	Name        *string
	ContentType *string
	Description *string
	Schema      *string
}

// Models is the model sub-API.
type Models interface {
	CreateModel(ctx context.Context, apiID string, in *CreateModelInput) (*Model, error)
	GetModel(ctx context.Context, apiID, modelID string) (*Model, error)
	GetModels(ctx context.Context, apiID string, page *PageInput) ([]Model, string, error)
	UpdateModel(ctx context.Context, apiID, modelID string, in *UpdateModelInput) (*Model, error)
	DeleteModel(ctx context.Context, apiID, modelID string) error
	GetModelTemplate(ctx context.Context, apiID, modelID string) (string, error)
}

// ImportOptions are the query parameters of ImportApi and ReimportApi.
type ImportOptions struct {
	BasePath       string // ignore (default), prepend or split
	FailOnWarnings bool
}

// ImportResult is the outcome of ImportApi or ReimportApi.
type ImportResult struct {
	API        *API
	Warnings   []string
	ImportInfo []string
}

// ExportInput carries the parameters of ExportApi.
type ExportInput struct {
	Specification     string // OAS30
	OutputType        string // JSON or YAML
	StageName         string
	ExportVersion     string
	IncludeExtensions bool
}

// ImportExport is the OpenAPI import and export sub-API for HTTP APIs.
type ImportExport interface {
	ImportAPI(ctx context.Context, body string, opts ImportOptions) (*ImportResult, error)
	ReimportAPI(ctx context.Context, apiID, body string, opts ImportOptions) (*ImportResult, error)
	ExportAPI(ctx context.Context, apiID string, in *ExportInput) ([]byte, error)
}
