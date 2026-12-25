package cloudbilling

import "encoding/json"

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

// clone returns a deep copy of the budget.
func (b *Budget) clone() *Budget {
	cp := *b
	cp.BudgetFilter = cloneRaw(b.BudgetFilter)
	cp.NotificationsRule = cloneRaw(b.NotificationsRule)

	if b.ThresholdRules != nil {
		cp.ThresholdRules = append([]ThresholdRule(nil), b.ThresholdRules...)
	}

	if b.Amount != nil {
		amt := *b.Amount
		amt.LastPeriodAmount = cloneRaw(b.Amount.LastPeriodAmount)

		if b.Amount.SpecifiedAmount != nil {
			m := *b.Amount.SpecifiedAmount
			amt.SpecifiedAmount = &m
		}

		cp.Amount = &amt
	}

	return &cp
}

func cloneRaw(in json.RawMessage) json.RawMessage {
	if in == nil {
		return nil
	}

	return append(json.RawMessage(nil), in...)
}
