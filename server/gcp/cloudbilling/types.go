package cloudbilling

import billingprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudbilling"

// listBillingAccountsResponse is the billingAccounts.list body.
type listBillingAccountsResponse struct {
	BillingAccounts []*billingprov.BillingAccount `json:"billingAccounts,omitempty"`
	NextPageToken   string                        `json:"nextPageToken,omitempty"`
}

// listProjectBillingInfoResponse is the billingAccounts.projects.list body.
type listProjectBillingInfoResponse struct {
	ProjectBillingInfo []*billingprov.ProjectBillingInfo `json:"projectBillingInfo,omitempty"`
	NextPageToken      string                            `json:"nextPageToken,omitempty"`
}

// listServicesResponse is the services.list body.
type listServicesResponse struct {
	Services      []*billingprov.Service `json:"services,omitempty"`
	NextPageToken string                 `json:"nextPageToken,omitempty"`
}

// listSkusResponse is the services.skus.list body.
type listSkusResponse struct {
	Skus          []*billingprov.SKU `json:"skus,omitempty"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}

// listBudgetsResponse is the budgets.list body.
type listBudgetsResponse struct {
	Budgets       []*billingprov.Budget `json:"budgets,omitempty"`
	NextPageToken string                `json:"nextPageToken,omitempty"`
}
