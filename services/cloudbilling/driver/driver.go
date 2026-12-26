// Package driver defines the Cloud Billing control plane contract: billing
// accounts, project billing links, budgets and the service and SKU catalog. It
// is GCP-only. The types carry the JSON names of the cloudbilling v1 and
// billingbudgets v1 APIs.
package driver

import (
	"context"
	"encoding/json"
)

// CloudBilling is the Cloud Billing and Budget API control plane. Accounts are
// addressed by id, the {id} of "billingAccounts/{id}", budgets by account id
// and budget id, projects by project id.
//
//cloudemu:primary
type CloudBilling interface {
	CreateBillingAccount(ctx context.Context, account *BillingAccount) (*BillingAccount, error)
	GetBillingAccount(ctx context.Context, accountID string) (*BillingAccount, error)
	// ListBillingAccounts returns every account sorted by name.
	ListBillingAccounts(ctx context.Context) ([]BillingAccount, error)
	// PatchBillingAccount sets the display name; an empty one changes nothing.
	PatchBillingAccount(ctx context.Context, accountID, displayName string) (*BillingAccount, error)

	// GetProjectBillingInfo reports a project with no link as a record with
	// billing disabled, not as NotFound.
	GetProjectBillingInfo(ctx context.Context, project string) (*ProjectBillingInfo, error)
	// UpdateProjectBillingInfo links a project to the account named
	// accountName ("billingAccounts/{id}"), or unlinks it when it is empty.
	UpdateProjectBillingInfo(ctx context.Context, project, accountName string) (*ProjectBillingInfo, error)
	// ListProjectBillingInfo returns the links to an account sorted by project.
	ListProjectBillingInfo(ctx context.Context, accountID string) ([]ProjectBillingInfo, error)

	CreateBudget(ctx context.Context, accountID string, budget *Budget) (*Budget, error)
	GetBudget(ctx context.Context, accountID, budgetID string) (*Budget, error)
	// ListBudgets returns the budgets of an account sorted by name.
	ListBudgets(ctx context.Context, accountID string) ([]Budget, error)
	// PatchBudget overlays the set fields of patch; its name and etag are
	// ignored.
	PatchBudget(ctx context.Context, accountID, budgetID string, patch *Budget) (*Budget, error)
	DeleteBudget(ctx context.Context, accountID, budgetID string) error

	// ListServices returns the public service catalog.
	ListServices(ctx context.Context) ([]Service, error)
	// ListSkus returns the SKUs of one catalog service.
	ListSkus(ctx context.Context, serviceID string) ([]SKU, error)
}

// AccountsPrefix starts every billing account name.
const AccountsPrefix = "billingAccounts/"

// BillingAccount mirrors cloudbilling.BillingAccount. Name has the form
// "billingAccounts/{id}".
type BillingAccount struct {
	Name                 string `json:"name"`
	Open                 bool   `json:"open"`
	DisplayName          string `json:"displayName,omitempty"`
	MasterBillingAccount string `json:"masterBillingAccount,omitempty"`
	Parent               string `json:"parent,omitempty"`
	CurrencyCode         string `json:"currencyCode,omitempty"`
}

// ProjectBillingInfo mirrors cloudbilling.ProjectBillingInfo. Name has the
// form "projects/{projectId}/billingInfo".
type ProjectBillingInfo struct {
	Name               string `json:"name"`
	ProjectID          string `json:"projectId"`
	BillingAccountName string `json:"billingAccountName,omitempty"`
	BillingEnabled     bool   `json:"billingEnabled"`
}

// Service mirrors cloudbilling.Service. Name has the form
// "services/{serviceId}".
type Service struct {
	Name               string `json:"name"`
	ServiceID          string `json:"serviceId"`
	DisplayName        string `json:"displayName,omitempty"`
	BusinessEntityName string `json:"businessEntityName,omitempty"`
}

// Money mirrors google.type.Money. Units is JSON-encoded as a string, matching
// the Cloud Billing wire format the SDK expects.
type Money struct {
	CurrencyCode string `json:"currencyCode,omitempty"`
	Units        int64  `json:"units,omitempty,string"`
	Nanos        int64  `json:"nanos,omitempty"`
}

// PricingExpression is the tiered-rate portion of a SKU's pricing info.
type PricingExpression struct {
	UsageUnit            string       `json:"usageUnit,omitempty"`
	UsageUnitDescription string       `json:"usageUnitDescription,omitempty"`
	BaseUnit             string       `json:"baseUnit,omitempty"`
	DisplayQuantity      float64      `json:"displayQuantity,omitempty"`
	TieredRates          []TieredRate `json:"tieredRates,omitempty"`
}

// TieredRate is one price tier within a PricingExpression.
type TieredRate struct {
	StartUsageAmount float64 `json:"startUsageAmount,omitempty"`
	UnitPrice        *Money  `json:"unitPrice,omitempty"`
}

// PricingInfo mirrors cloudbilling.PricingInfo (the subset the emulator seeds).
type PricingInfo struct {
	Summary                string             `json:"summary,omitempty"`
	CurrencyConversionRate float64            `json:"currencyConversionRate,omitempty"`
	PricingExpression      *PricingExpression `json:"pricingExpression,omitempty"`
}

// SKU mirrors cloudbilling.Sku. Name has the form
// "services/{serviceId}/skus/{skuId}".
type SKU struct {
	Name                string        `json:"name"`
	SkuID               string        `json:"skuId"`
	Description         string        `json:"description,omitempty"`
	ServiceProviderName string        `json:"serviceProviderName,omitempty"`
	ServiceRegions      []string      `json:"serviceRegions,omitempty"`
	PricingInfo         []PricingInfo `json:"pricingInfo,omitempty"`
}

// Budget mirrors billingbudgets.GoogleCloudBillingBudgetsV1Budget. Name has
// the form "billingAccounts/{id}/budgets/{budgetId}". The deeply-nested
// optional budgetFilter and notificationsRule sub-objects are carried verbatim
// as raw JSON so any field the client sets round-trips exactly.
type Budget struct {
	Name              string          `json:"name"`
	DisplayName       string          `json:"displayName,omitempty"`
	Amount            *BudgetAmount   `json:"amount,omitempty"`
	BudgetFilter      json.RawMessage `json:"budgetFilter,omitempty"`
	ThresholdRules    []ThresholdRule `json:"thresholdRules,omitempty"`
	NotificationsRule json.RawMessage `json:"notificationsRule,omitempty"`
	OwnershipScope    string          `json:"ownershipScope,omitempty"`
	Etag              string          `json:"etag,omitempty"`
}

// BudgetAmount mirrors GoogleCloudBillingBudgetsV1BudgetAmount.
type BudgetAmount struct {
	SpecifiedAmount  *Money          `json:"specifiedAmount,omitempty"`
	LastPeriodAmount json.RawMessage `json:"lastPeriodAmount,omitempty"`
}

// ThresholdRule mirrors GoogleCloudBillingBudgetsV1ThresholdRule.
type ThresholdRule struct {
	ThresholdPercent float64 `json:"thresholdPercent,omitempty"`
	SpendBasis       string  `json:"spendBasis,omitempty"`
}
