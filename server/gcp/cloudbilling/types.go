package cloudbilling

import "github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"

// listBillingAccountsResponse is the billingAccounts.list body.
type listBillingAccountsResponse struct {
	BillingAccounts []driver.BillingAccount `json:"billingAccounts,omitempty"`
	NextPageToken   string                  `json:"nextPageToken,omitempty"`
}

// listProjectBillingInfoResponse is the billingAccounts.projects.list body.
type listProjectBillingInfoResponse struct {
	ProjectBillingInfo []driver.ProjectBillingInfo `json:"projectBillingInfo,omitempty"`
	NextPageToken      string                      `json:"nextPageToken,omitempty"`
}

// listServicesResponse is the services.list body.
type listServicesResponse struct {
	Services      []driver.Service `json:"services,omitempty"`
	NextPageToken string           `json:"nextPageToken,omitempty"`
}

// listSkusResponse is the services.skus.list body.
type listSkusResponse struct {
	Skus          []driver.SKU `json:"skus,omitempty"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

// listBudgetsResponse is the budgets.list body.
type listBudgetsResponse struct {
	Budgets       []driver.Budget `json:"budgets,omitempty"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
}
