package driver

import (
	"context"
)

// AppServicePlans is an optional capability: Azure App Service plans.
// providers/azure/functions implements it.
type AppServicePlans interface {
	// CreateAppServicePlan creates or replaces a plan.
	// An empty SKU tier is derived from the SKU name.
	CreateAppServicePlan(ctx context.Context, p AppServicePlan) (*AppServicePlan, error)
	// GetAppServicePlan returns one plan, or NotFound.
	GetAppServicePlan(ctx context.Context, subscription, resourceGroup, name string) (*AppServicePlan, error)
	// PatchAppServicePlan changes what patch sets and returns the plan, or NotFound.
	// A change of the OS is InvalidArgument with AzureReasonBadRequest.
	PatchAppServicePlan(ctx context.Context, subscription, resourceGroup, name string, patch AppServicePlanPatch) (*AppServicePlan, error)
	// DeleteAppServicePlan deletes a plan that no site uses.
	DeleteAppServicePlan(ctx context.Context, subscription, resourceGroup, name string) error
	// ListAppServicePlans returns a resource group's plans, or a subscription's when resourceGroup is empty.
	ListAppServicePlans(ctx context.Context, subscription, resourceGroup string) ([]AppServicePlan, error)
}

// AppServicePlan is an Azure App Service plan (Microsoft.Web/serverfarms), the
// resource that carries the pricing tier an App Service or Function App bills
// on. Only the cost-relevant SKU is modeled.
type AppServicePlan struct {
	Name string
	// Subscription and ResourceGroup scope the plan's storage key
	// (planKey): unlike a Web App name, an App Service plan name is only
	// required to be unique within a resource group, so two different
	// resource groups (even in the same subscription) can each have a plan
	// named e.g. "default".
	Subscription  string
	ResourceGroup string
	ID            string
	Location      string
	SKUName       string // F1 / B1 / S1 / P1v3 / Y1 (Consumption) / EP1 (Elastic Premium)
	SKUTier       string // Free / Basic / Standard / PremiumV3 / Dynamic / ElasticPremium
	Kind          string // app / functionapp / linux
	Capacity      int
	Tags          map[string]string

	// Plan properties a caller can change after create (armappservice
	// PlanProperties / PlanPatchResourceProperties).
	Reserved                  bool // true for a Linux plan
	PerSiteScaling            bool
	ZoneRedundant             bool
	MaximumElasticWorkerCount int // Elastic Premium burst ceiling
}

// AppServicePlanPatch is a partial App Service plan update (ARM PATCH
// .../serverfarms/{name}). A nil field leaves the stored value untouched; a
// non-nil Tags map replaces the plan's tags wholesale.
type AppServicePlanPatch struct {
	Kind                      *string
	SKUName                   *string
	SKUTier                   *string
	Capacity                  *int
	Tags                      map[string]string
	Reserved                  *bool
	PerSiteScaling            *bool
	ZoneRedundant             *bool
	MaximumElasticWorkerCount *int
}

// AzureReasonBadRequest is the ARM code of a refused change of a plan's OS.
// https://github.com/Azure/bicep/issues/5724
const AzureReasonBadRequest = "BadRequest"
