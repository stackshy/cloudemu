package functions

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var _ driver.AppServicePlans = (*Mock)(nil)

// App Service plan pricing tiers, the tier real Azure derives from a SKU name
// when the caller omits it (azurerm sends only the SKU name + capacity).
const (
	tierFree             = "Free"
	tierShared           = "Shared"
	tierBasic            = "Basic"
	tierStandard         = "Standard"
	tierPremium          = "Premium"
	tierPremiumV2        = "PremiumV2"
	tierPremiumV3        = "PremiumV3"
	tierDynamic          = "Dynamic"
	tierElasticPremium   = "ElasticPremium"
	tierIsolated         = "Isolated"
	tierIsolatedV2       = "IsolatedV2"
	tierWorkflowStandard = "WorkflowStandard"
)

// deriveSKUTier maps an App Service plan SKU name to its pricing tier the way
// real Azure does server-side when a create omits the tier: Y->Dynamic (Consumption),
// EP->ElasticPremium, WS->WorkflowStandard (Logic Apps), B->Basic, S->Standard,
// P#v2->PremiumV2, P#v3->PremiumV3, P(other)->Premium, F->Free, D->Shared,
// I(#v2)->IsolatedV2 else Isolated. An unrecognized name falls back to Standard
// rather than forcing Dynamic (which would mis-bill a dedicated plan).
func deriveSKUTier(skuName string) string {
	name := strings.ToUpper(strings.TrimSpace(skuName))
	if name == "" {
		return tierDynamic
	}

	// Longest prefixes first so EP/WS win over the single-letter matches.
	prefixes := []struct{ prefix, tier string }{
		{"EP", tierElasticPremium},
		{"WS", tierWorkflowStandard},
		{"Y", tierDynamic},
		{"F", tierFree},
		{"D", tierShared},
		{"B", tierBasic},
		{"S", tierStandard},
	}
	for _, p := range prefixes {
		if strings.HasPrefix(name, p.prefix) {
			return p.tier
		}
	}

	if strings.HasPrefix(name, "P") {
		return premiumTier(name)
	}

	if strings.HasPrefix(name, "I") {
		if strings.HasSuffix(name, "V2") {
			return tierIsolatedV2
		}

		return tierIsolated
	}

	return tierStandard
}

// premiumTier resolves the three Premium generations (legacy P#, P#v2, P#v3).
func premiumTier(name string) string {
	switch {
	case strings.HasSuffix(name, "V2"):
		return tierPremiumV2
	case strings.HasSuffix(name, "V3"):
		return tierPremiumV3
	default:
		return tierPremium
	}
}

// planKey builds the composite key AppServicePlans are stored under, so a
// plan named "default" in one resource group can never collide with (or be
// overwritten by) a same-named plan in another resource group.
func planKey(subscription, resourceGroup, name string) string {
	return subscription + "/" + resourceGroup + "/" + name
}

// CreateAppServicePlan stores a plan, defaulting the fields real Azure fills in.
//
//nolint:gocritic // p is a value seed matching the CreateScaleSet convention.
func (m *Mock) CreateAppServicePlan(_ context.Context, p driver.AppServicePlan) (*driver.AppServicePlan, error) {
	if p.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "app service plan name is required")
	}

	if len(p.Name) > maxPlanName {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"app service plan name %q is not valid: 1 to 60 characters", p.Name)
	}

	if p.SKUName != "" && !knownPlanSKU(p.SKUName) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "sku name %q is not valid", p.SKUName)
	}

	if p.Capacity < 0 || p.Capacity > 100 {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "sku capacity %d is not valid", p.Capacity)
	}

	if p.ID == "" {
		p.ID = fmt.Sprintf(
			"/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Web/serverfarms/%s", p.Name)
	}

	if p.Location == "" {
		p.Location = m.opts.Region
	}

	if p.SKUName == "" {
		p.SKUName = "Y1"
	}

	if p.SKUTier == "" {
		p.SKUTier = deriveSKUTier(p.SKUName)
	}

	if p.Capacity == 0 {
		p.Capacity = 1
	}

	stored := p

	m.plans.Set(planKey(p.Subscription, p.ResourceGroup, p.Name), &stored)

	out := stored

	return &out, nil
}

// GetAppServicePlan returns one App Service plan scoped to the given
// subscription and resource group, or NotFound.
func (m *Mock) GetAppServicePlan(_ context.Context, subscription, resourceGroup, name string) (*driver.AppServicePlan, error) {
	p, ok := m.plans.Get(planKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "app service plan %s not found", name)
	}

	out := *p

	return &out, nil
}

// DeleteAppServicePlan removes one App Service plan scoped to the given
// subscription and resource group, or NotFound. A plan that still has a Web App
// assigned to it (any site whose ServerFarmID targets the plan's ARM id) cannot
// be deleted: real Azure answers 409 Conflict ("Server farm ... cannot be
// deleted because it has web app(s) assigned to it"), so the delete is rejected
// with FailedPrecondition (mapped to 409 by the wire layer) rather than
// silently leaving every site pointing at a plan that no longer exists.
func (m *Mock) DeleteAppServicePlan(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Web/serverfarms", name)

	if _, ok := m.plans.Get(planKey(subscription, resourceGroup, name)); !ok {
		return cerrors.Newf(cerrors.NotFound, "app service plan %s not found", name)
	}

	if site := m.planAssignedSite(subscription, resourceGroup, name); site != "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"Server farm %q cannot be deleted because it has web app(s) assigned to it (site %q)", name, site)
	}

	m.plans.Delete(planKey(subscription, resourceGroup, name))

	return nil
}

// Purge deletes every site (function app or web app) and then
// every App Service plan recorded under the resource group. Sites go first so a
// plan is no longer referenced when it is deleted. A plan still referenced by a
// site in another resource group stays in place and is reported, as the real
// Azure delete of that plan fails. It backs the ARM resource-group delete
// cascade.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	sites, _ := m.ListSiteMeta(ctx, "", "")

	var errs []error

	for i := range sites {
		s := &sites[i]
		if !inGroup(s.Subscription, s.ResourceGroup, in.Subscription, in.ResourceGroup) {
			continue
		}

		if err := m.DeleteFunctionScoped(ctx, s.Subscription, s.ResourceGroup, s.Name); err != nil &&
			!cerrors.IsNotFound(err) {
			errs = append(errs, err)
			continue
		}

		// A site with no deployed function record is not removed above.
		_ = m.DeleteSiteMeta(ctx, s.Subscription, s.ResourceGroup, s.Name)
	}

	for _, p := range m.plans.SortedValues() {
		if !inGroup(p.Subscription, p.ResourceGroup, in.Subscription, in.ResourceGroup) {
			continue
		}

		if err := m.DeleteAppServicePlan(ctx, p.Subscription, p.ResourceGroup, p.Name); err != nil &&
			!cerrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}

	return stderrors.Join(errs...)
}

// inGroup reports whether a record's subscription and resource group fall in
// the purged group. Names compare case-insensitively; an empty subscription on
// either side matches, as the emulator serves a single estate.
func inGroup(recSub, recRG, subscription, resourceGroup string) bool {
	return scope.Scope{Subscription: recSub, ResourceGroup: recRG}.InResourceGroup(subscription, resourceGroup)
}

// planAssignedSite returns the name of a site still assigned to the named plan
// (its ServerFarmID equal to the plan's ARM id), or "" when none reference it.
// A site's plan may live in a different resource group than the site, so every
// site in the subscription is a candidate, the join mirrors listPlanWebApps.
func (m *Mock) planAssignedSite(subscription, resourceGroup, name string) string {
	planID := idgen.AzureID(subscription, resourceGroup, "Microsoft.Web", "serverfarms", name)

	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	for _, meta := range m.sites.SortedValues() {
		if strings.EqualFold(meta.ServerFarmID, planID) {
			return meta.Name
		}
	}

	return ""
}

// ListAppServicePlans returns the App Service plans in the given resource
// group, or all plans in the subscription when resourceGroup is empty, or
// every stored plan when subscription is also empty (the resource-discovery
// / cost walkers, which have no ARM request scope to filter by).
func (m *Mock) ListAppServicePlans(_ context.Context, subscription, resourceGroup string) ([]driver.AppServicePlan, error) {
	stored := m.plans.SortedValues()

	out := make([]driver.AppServicePlan, 0, len(stored))

	for _, p := range stored {
		if subscription != "" && p.Subscription != subscription {
			continue
		}

		if resourceGroup != "" && !strings.EqualFold(p.ResourceGroup, resourceGroup) {
			continue
		}

		out = append(out, *p)
	}

	return out, nil
}

// knownPlanSKU reports whether name is an App Service plan SKU.
func knownPlanSKU(name string) bool {
	switch strings.ToUpper(name) {
	case "F1", "D1", "B1", "B2", "B3", "S1", "S2", "S3",
		"P1", "P2", "P3", "P1V2", "P2V2", "P3V2",
		"P0V3", "P1V3", "P2V3", "P3V3", "P1MV3", "P2MV3", "P3MV3", "P4MV3", "P5MV3",
		"I1", "I2", "I3", "I1V2", "I2V2", "I3V2", "I4V2", "I5V2", "I6V2",
		"Y1", "EP1", "EP2", "EP3", "WS1", "WS2", "WS3":
		return true
	}

	return false
}

const maxPlanName = 60
