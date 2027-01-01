// Package driver defines the contract for AWS Service Quotas (API version
// 2019-06-24): the quotas of each service in one region, and the requests to
// raise them.
//
// Service Quotas is AWS-only: Azure and GCP serve their quotas inside each
// service's own API. Quotas are reported here, not enforced on the resources
// a service creates.
package driver

import (
	"context"
	"time"
)

// Status is where a quota increase request stands.
type Status string

// Statuses of a quota increase request.
const (
	StatusPending    Status = "PENDING"
	StatusCaseOpened Status = "CASE_OPENED"
	StatusApproved   Status = "APPROVED"
	StatusDenied     Status = "DENIED"
	// StatusCaseClosed is a request whose support case was closed.
	StatusCaseClosed Status = "CASE_CLOSED"
	// StatusNotApproved is a request that could not be approved without a
	// support case.
	StatusNotApproved Status = "NOT_APPROVED"
	// StatusInvalidRequest is a resource-level request whose resource ARN is
	// invalid.
	StatusInvalidRequest Status = "INVALID_REQUEST"
)

// Levels a quota value or an increase request applies at.
const (
	LevelAccount  = "ACCOUNT"
	LevelResource = "RESOURCE"
	LevelAll      = "ALL" // both, as a filter
)

// ContextAll is the context id of the account-level value of a resource-level
// quota: it applies to every resource without a value of its own.
const ContextAll = "*"

// PeriodSecond is the period unit of a per-second rate quota.
const PeriodSecond = "SECOND"

// States of the quota request template.
const (
	TemplateAssociated    = "ASSOCIATED"
	TemplateDisassociated = "DISASSOCIATED"
)

// Reasons of the errors that differ from the answer their code has.
const (
	ReasonValidation             = "ValidationException"
	ReasonInvalidPageToken       = "InvalidPaginationTokenException"
	ReasonTooManyTags            = "TooManyTagsException"
	ReasonTagPolicyViolation     = "TagPolicyViolationException"
	ReasonTemplateNotInUse       = "ServiceQuotaTemplateNotInUseException"
	ReasonTemplateRegionNotValid = "TemplatesNotAvailableInRegionException"
)

// ServiceQuotas is the Service Quotas API of one region.
//
// A member that breaks a constraint of the API reference is InvalidArgument
// with ReasonValidation, and a service or quota the region does not know is
// NotFound. A list with pages returns the token of the next page, "" on the
// last; any other token is InvalidArgument with ReasonInvalidPageToken.
//
//cloudemu:primary
type ServiceQuotas interface {
	// GetServiceQuota returns a quota with the value applied to the account.
	GetServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*Quota, error)
	// GetAWSDefaultServiceQuota returns a quota with its AWS default value.
	GetAWSDefaultServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*Quota, error)
	// ListServiceQuotas returns a service's quotas with their applied values,
	// ordered by code, or the quotas of every service when serviceCode is empty.
	// QuotaPager has the filters and pages of the API operation.
	ListServiceQuotas(ctx context.Context, serviceCode string) ([]Quota, error)
	// ListAWSDefaultServiceQuotas is ListServiceQuotas with the AWS default
	// values.
	ListAWSDefaultServiceQuotas(ctx context.Context, serviceCode string) ([]Quota, error)

	// RequestServiceQuotaIncrease records a request to raise a quota. The
	// quota must be adjustable and desired above its applied value, else it is
	// InvalidArgument.
	RequestServiceQuotaIncrease(ctx context.Context, serviceCode, quotaCode string, desired float64) (*ChangeRequest, error)
	// GetRequestedServiceQuotaChange returns one request by its id.
	GetRequestedServiceQuotaChange(ctx context.Context, requestID string) (*ChangeRequest, error)
	// ListRequestedServiceQuotaChangeHistory returns the requests, newest
	// first, of one service and quota; an empty code takes every one. Requests
	// for one resource are left out: ask for them with HistoryPager.
	ListRequestedServiceQuotaChangeHistory(ctx context.Context, serviceCode, quotaCode string) ([]ChangeRequest, error)
}

// ServiceLister is an OPTIONAL capability, discovered by type assertion: it
// lists the services integrated with Service Quotas.
type ServiceLister interface {
	// ListServices returns the services integrated with Service Quotas, ordered
	// by code. A service can be without quotas.
	ListServices(ctx context.Context, in *ListServicesInput) (services []Service, next string, err error)
}

// ContextGetter is an OPTIONAL capability, discovered by type assertion: it
// reads the value a quota has for one resource.
type ContextGetter interface {
	// GetServiceQuotaForContext is GetServiceQuota for one resource. A resource
	// without a value of its own gets the account-level one.
	GetServiceQuotaForContext(ctx context.Context, in *GetQuotaInput) (*Quota, error)
}

// QuotaPager is an OPTIONAL capability, discovered by type assertion: the
// quota lists with the filters and pages of the API operations.
type QuotaPager interface {
	// ListServiceQuotasPage returns one page of a service's applied quotas,
	// ordered by code, the account-level value before the ones of resources.
	ListServiceQuotasPage(ctx context.Context, in *ListQuotasInput) (quotas []Quota, next string, err error)
	// ListAWSDefaultServiceQuotasPage is one page of a service's quotas with the
	// AWS default values. It reads the service code and the page of in.
	ListAWSDefaultServiceQuotasPage(ctx context.Context, in *ListQuotasInput) (quotas []Quota, next string, err error)
}

// IncreaseRequester is an OPTIONAL capability, discovered by type assertion: it
// requests an increase with every member of the API operation.
type IncreaseRequester interface {
	// RequestServiceQuotaIncreaseWithOptions is RequestServiceQuotaIncrease with
	// every member of the API operation. The answer is the request as recorded,
	// PENDING; its review ends after the review delay of the region. A second
	// open request for the same quota is AlreadyExists.
	RequestServiceQuotaIncreaseWithOptions(ctx context.Context, in *IncreaseInput) (*ChangeRequest, error)
}

// SupportCaseCreator is an OPTIONAL capability, discovered by type assertion: it
// opens a support case for an increase request.
type SupportCaseCreator interface {
	// CreateSupportCase opens a support case for a pending request, which is
	// then CASE_OPENED. A request with a case is AlreadyExists, a decided one
	// FailedPrecondition.
	CreateSupportCase(ctx context.Context, requestID string) (*ChangeRequest, error)
}

// HistoryPager is an OPTIONAL capability, discovered by type assertion: the
// request history with the filters and pages of the API operations.
type HistoryPager interface {
	// ListRequestedServiceQuotaChangeHistoryPage returns one page of the
	// requests, newest first. An empty service code takes every service; the
	// quota code of in is not read.
	ListRequestedServiceQuotaChangeHistoryPage(ctx context.Context, in *HistoryInput) (reqs []ChangeRequest, next string, err error)
	// ListRequestedServiceQuotaChangeHistoryByQuota returns one page of the
	// requests for one quota, newest first.
	ListRequestedServiceQuotaChangeHistoryByQuota(ctx context.Context, in *HistoryInput) (reqs []ChangeRequest, next string, err error)
}

// Tagger is an OPTIONAL capability, discovered by type assertion: the
// tags on applied quotas.
type Tagger interface {
	// ListTagsForResource returns the tags of the quota with this ARN, ordered
	// by key.
	ListTagsForResource(ctx context.Context, resourceARN string) ([]Tag, error)
	// TagResource adds tags to an applied quota or replaces their values. A
	// quota that still has its default value is NotFound.
	TagResource(ctx context.Context, resourceARN string, tags []Tag) error
	// UntagResource removes tags from a quota. A key it does not have is
	// ignored.
	UntagResource(ctx context.Context, resourceARN string, tagKeys []string) error
}

// RequestTemplate is an OPTIONAL capability, discovered by type assertion: the
// quota request template of an organization.
type RequestTemplate interface {
	// AssociateServiceQuotaTemplate turns the quota request template on for new
	// accounts. The template operations work in us-east-1 only and fail with
	// ReasonTemplateRegionNotValid elsewhere.
	AssociateServiceQuotaTemplate(ctx context.Context) error
	// DisassociateServiceQuotaTemplate turns the template off and keeps its
	// requests. A template that is off is FailedPrecondition.
	DisassociateServiceQuotaTemplate(ctx context.Context) error
	// GetAssociationForServiceQuotaTemplate returns TemplateAssociated or
	// TemplateDisassociated.
	GetAssociationForServiceQuotaTemplate(ctx context.Context) (string, error)
	// PutServiceQuotaIncreaseRequestIntoTemplate adds an increase to the
	// template or replaces the one for the same Region and quota.
	PutServiceQuotaIncreaseRequestIntoTemplate(ctx context.Context, in *PutTemplateRequestInput) (*TemplateRequest, error)
	// GetServiceQuotaIncreaseRequestFromTemplate returns one increase.
	GetServiceQuotaIncreaseRequestFromTemplate(ctx context.Context, key TemplateKey) (*TemplateRequest, error)
	// DeleteServiceQuotaIncreaseRequestFromTemplate removes one increase.
	DeleteServiceQuotaIncreaseRequestFromTemplate(ctx context.Context, key TemplateKey) error
	// ListServiceQuotaIncreaseRequestsInTemplate returns one page of the
	// increases, ordered by Region, service and quota.
	ListServiceQuotaIncreaseRequestsInTemplate(
		ctx context.Context, in *ListTemplateRequestsInput) (reqs []TemplateRequest, next string, err error)
}

// Quota is one limit of a service.
type Quota struct {
	ARN          string  `json:"arn,omitempty"`
	ServiceCode  string  `json:"serviceCode"`
	ServiceName  string  `json:"serviceName"`
	QuotaCode    string  `json:"quotaCode"`
	QuotaName    string  `json:"quotaName"`
	Unit         string  `json:"unit"`
	DefaultValue float64 `json:"defaultValue"`
	Value        float64 `json:"value"` // the applied value; the default until it is raised
	Adjustable   bool    `json:"adjustable"`
	GlobalQuota  bool    `json:"globalQuota"`
	Period       Period  `json:"period,omitzero"`
	Context      Context `json:"context,omitzero"`
	// AppliedAtLevel is the level Value applies at. It is empty on a default
	// quota, which is not applied at any level.
	AppliedAtLevel string `json:"appliedAtLevel,omitempty"`
}

// Period is the time span a rate quota is measured over. The zero value means
// the quota is not a rate.
type Period struct {
	Unit  string `json:"unit"`
	Value int    `json:"value"`
}

// Context is the resource a resource-level quota applies to. The zero value
// means the quota is account-level.
type Context struct {
	ID        string `json:"id"` // a resource ARN, or ContextAll
	Scope     string `json:"scope"`
	ScopeType string `json:"scopeType"` // the resource type, such as AWS::OpenSearchService::Domain
}

// Service is a service integrated with Service Quotas.
type Service struct {
	Code string
	Name string
}

// ChangeRequest is one request to raise a quota.
type ChangeRequest struct {
	ID           string    `json:"id"`
	QuotaARN     string    `json:"quotaArn"`
	ServiceCode  string    `json:"serviceCode"`
	ServiceName  string    `json:"serviceName"`
	QuotaCode    string    `json:"quotaCode"`
	QuotaName    string    `json:"quotaName"`
	Unit         string    `json:"unit"`
	DesiredValue float64   `json:"desiredValue"`
	Status       Status    `json:"status"`
	GlobalQuota  bool      `json:"globalQuota"`
	Created      time.Time `json:"created"`
	LastUpdated  time.Time `json:"lastUpdated"`
	// CaseID is the support case, "" when none was opened.
	CaseID string `json:"caseId,omitempty"`
	// Requester is a JSON document with the account and the ARN of who made the
	// request, "" when the caller gave no ARN.
	Requester string `json:"requester,omitempty"`
	// RequestedAtLevel is LevelResource for a request for one resource and
	// LevelAccount for the others.
	RequestedAtLevel string `json:"requestedAtLevel,omitempty"`
	// Context is set for a resource-level quota.
	Context Context `json:"context,omitzero"`
}

// GetQuotaInput selects a quota and the resource it applies to. An empty
// ContextID or ContextAll is the account-level value; only a resource-level
// quota takes an ARN.
type GetQuotaInput struct {
	ServiceCode string
	QuotaCode   string
	ContextID   string
}

// Page selects a page of a list: up to MaxResults items, 1 to 100 and 100 when
// nil, after NextToken.
type Page struct {
	MaxResults *int
	NextToken  string
}

// ListServicesInput selects a page of the services.
type ListServicesInput struct {
	Page Page
}

// ListQuotasInput selects quotas of one service. A QuotaCode narrows the list
// to that quota. AppliedAtLevel is a Level constant, LevelAccount when empty.
type ListQuotasInput struct {
	ServiceCode    string
	QuotaCode      string
	AppliedAtLevel string
	Page           Page
}

// IncreaseInput describes an increase to request.
type IncreaseInput struct {
	ServiceCode  string
	QuotaCode    string
	DesiredValue *float64 // required
	// ContextID is the ARN of the resource the increase is for. Empty or
	// ContextAll asks for an account-level increase.
	ContextID string
	// CallerARN is who asks for the increase.
	CallerARN string
	// NoSupportCase refuses a support case. AWS documents that such a request
	// ends NOT_APPROVED.
	NoSupportCase bool
}

// HistoryInput selects increase requests. An empty Status takes every one.
// RequestedAtLevel is a Level constant, LevelAccount when empty.
type HistoryInput struct {
	ServiceCode      string
	QuotaCode        string
	Status           Status
	RequestedAtLevel string
	Page             Page
}

// Tag is a tag of a quota. Value is required and can be empty.
type Tag struct {
	Key   string
	Value *string
}

// TemplateKey identifies an increase of the quota request template.
type TemplateKey struct {
	Region      string
	ServiceCode string
	QuotaCode   string
}

// PutTemplateRequestInput is an increase for the quota request template.
type PutTemplateRequestInput struct {
	TemplateKey

	DesiredValue *float64 // required
}

// ListTemplateRequestsInput selects increases of the template. An empty Region
// or ServiceCode takes every one.
type ListTemplateRequestsInput struct {
	Region      string
	ServiceCode string
	Page        Page
}

// TemplateRequest is one increase in the quota request template: what AWS asks
// for in Region when an account joins the organization.
type TemplateRequest struct {
	Region       string  `json:"region"`
	ServiceCode  string  `json:"serviceCode"`
	ServiceName  string  `json:"serviceName"`
	QuotaCode    string  `json:"quotaCode"`
	QuotaName    string  `json:"quotaName"`
	Unit         string  `json:"unit"`
	DesiredValue float64 `json:"desiredValue"`
	GlobalQuota  bool    `json:"globalQuota"`
}
