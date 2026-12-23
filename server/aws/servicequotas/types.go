package servicequotas

// Wire shapes of the Service Quotas API. A request member that decides whether
// a constraint applies when absent is a pointer.

// empty is the input or output of an operation that has no members.
type empty struct{}

type listServicesInput struct {
	pageInput
}

type serviceInfo struct {
	ServiceCode string `json:"ServiceCode"`
	ServiceName string `json:"ServiceName"`
}

type listServicesOutput struct {
	Services  []serviceInfo `json:"Services"`
	NextToken string        `json:"NextToken,omitempty"`
}

type getServiceQuotaInput struct {
	ServiceCode string `json:"ServiceCode"`
	QuotaCode   string `json:"QuotaCode"`
	ContextID   string `json:"ContextId"`
}

type listServiceQuotasInput struct {
	pageInput

	ServiceCode         string `json:"ServiceCode"`
	QuotaCode           string `json:"QuotaCode"`
	QuotaAppliedAtLevel string `json:"QuotaAppliedAtLevel"`
}

type requestIncreaseInput struct {
	ServiceCode        string   `json:"ServiceCode"`
	QuotaCode          string   `json:"QuotaCode"`
	DesiredValue       *float64 `json:"DesiredValue"`
	ContextID          string   `json:"ContextId"`
	SupportCaseAllowed *bool    `json:"SupportCaseAllowed"`
}

type requestIDInput struct {
	RequestID string `json:"RequestId"`
}

type listHistoryInput struct {
	pageInput

	ServiceCode           string `json:"ServiceCode"`
	QuotaCode             string `json:"QuotaCode"`
	Status                string `json:"Status"`
	QuotaRequestedAtLevel string `json:"QuotaRequestedAtLevel"`
}

// quotaPeriod is the time span of a rate quota.
type quotaPeriod struct {
	PeriodUnit  string `json:"PeriodUnit"`
	PeriodValue int    `json:"PeriodValue"`
}

// quotaContext is the resource a resource-level quota applies to.
type quotaContext struct {
	ContextID        string `json:"ContextId,omitempty"`
	ContextScope     string `json:"ContextScope"`
	ContextScopeType string `json:"ContextScopeType"`
}

// serviceQuota is the wire shape of a Service Quotas ServiceQuota.
type serviceQuota struct {
	ServiceCode         string        `json:"ServiceCode"`
	ServiceName         string        `json:"ServiceName"`
	QuotaArn            string        `json:"QuotaArn"`
	QuotaCode           string        `json:"QuotaCode"`
	QuotaName           string        `json:"QuotaName"`
	Value               float64       `json:"Value"`
	Unit                string        `json:"Unit"`
	Adjustable          bool          `json:"Adjustable"`
	GlobalQuota         bool          `json:"GlobalQuota"`
	Period              *quotaPeriod  `json:"Period,omitempty"`
	QuotaAppliedAtLevel string        `json:"QuotaAppliedAtLevel,omitempty"`
	QuotaContext        *quotaContext `json:"QuotaContext,omitempty"`
}

// requestedQuota is the wire shape of a RequestedServiceQuotaChange. Created and
// LastUpdated are epoch seconds, the AWS JSON protocol timestamp encoding.
type requestedQuota struct {
	ID                    string        `json:"Id"`
	CaseID                string        `json:"CaseId,omitempty"`
	ServiceCode           string        `json:"ServiceCode"`
	ServiceName           string        `json:"ServiceName"`
	QuotaArn              string        `json:"QuotaArn"`
	QuotaCode             string        `json:"QuotaCode"`
	QuotaName             string        `json:"QuotaName"`
	DesiredValue          float64       `json:"DesiredValue"`
	Status                string        `json:"Status"`
	Unit                  string        `json:"Unit"`
	GlobalQuota           bool          `json:"GlobalQuota"`
	Created               float64       `json:"Created"`
	LastUpdated           float64       `json:"LastUpdated"`
	Requester             string        `json:"Requester,omitempty"`
	QuotaRequestedAtLevel string        `json:"QuotaRequestedAtLevel"`
	QuotaContext          *quotaContext `json:"QuotaContext,omitempty"`
}

// requester is the JSON document AWS returns as the Requester string.
type requester struct {
	AccountID string `json:"accountId"`
	CallerArn string `json:"callerArn"`
}

type quotaOutput struct {
	Quota serviceQuota `json:"Quota"`
}

type listServiceQuotasOutput struct {
	Quotas    []serviceQuota `json:"Quotas"`
	NextToken string         `json:"NextToken,omitempty"`
}

type requestedQuotaOutput struct {
	RequestedQuota requestedQuota `json:"RequestedQuota"`
}

type listHistoryOutput struct {
	RequestedQuotas []requestedQuota `json:"RequestedQuotas"`
	NextToken       string           `json:"NextToken,omitempty"`
}

type tag struct {
	Key   string  `json:"Key"`
	Value *string `json:"Value"`
}

type tagsOutput struct {
	Tags []tag `json:"Tags"`
}

type resourceInput struct {
	ResourceARN string `json:"ResourceARN"`
}

type tagResourceInput struct {
	ResourceARN string `json:"ResourceARN"`
	Tags        []tag  `json:"Tags"`
}

type untagResourceInput struct {
	ResourceARN string   `json:"ResourceARN"`
	TagKeys     []string `json:"TagKeys"`
}

type associationOutput struct {
	Status string `json:"ServiceQuotaTemplateAssociationStatus"`
}

type templateRequestInput struct {
	AwsRegion    string   `json:"AwsRegion"`
	ServiceCode  string   `json:"ServiceCode"`
	QuotaCode    string   `json:"QuotaCode"`
	DesiredValue *float64 `json:"DesiredValue"`
}

type listTemplateRequestsInput struct {
	pageInput

	AwsRegion   string `json:"AwsRegion"`
	ServiceCode string `json:"ServiceCode"`
}

// templateRequest is the wire shape of a ServiceQuotaIncreaseRequestInTemplate.
type templateRequest struct {
	AwsRegion    string  `json:"AwsRegion"`
	ServiceCode  string  `json:"ServiceCode"`
	ServiceName  string  `json:"ServiceName"`
	QuotaCode    string  `json:"QuotaCode"`
	QuotaName    string  `json:"QuotaName"`
	DesiredValue float64 `json:"DesiredValue"`
	Unit         string  `json:"Unit"`
	GlobalQuota  bool    `json:"GlobalQuota"`
}

type templateRequestOutput struct {
	Request templateRequest `json:"ServiceQuotaIncreaseRequestInTemplate"`
}

type listTemplateRequestsOutput struct {
	Requests  []templateRequest `json:"ServiceQuotaIncreaseRequestInTemplateList"`
	NextToken string            `json:"NextToken,omitempty"`
}
