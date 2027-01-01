package functions

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"maps"
	"regexp"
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

// canonicalSKUTier is the tier of a SKU when tier is empty or differs from it only
// in case (the Azure CLI sends "STANDARD"), and tier as sent otherwise.
func canonicalSKUTier(skuName, tier string) string {
	if want := deriveSKUTier(skuName); tier == "" || strings.EqualFold(tier, want) {
		return want
	}

	return tier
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

	p.SKUTier = canonicalSKUTier(p.SKUName, p.SKUTier)

	if p.Capacity == 0 {
		p.Capacity = 1
	}

	if p.Capacity < 0 {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid sku.capacity %d: it must be at least 1.", p.Capacity)
	}

	return m.putAppServicePlan(&p)
}

// putAppServicePlan stores p, creating the plan or replacing an existing one.
// A replacement (an ARM re-PUT) is subject to the same checks as a PATCH, in one
// step with the write: in particular it cannot flip the plan's OS.
func (m *Mock) putAppServicePlan(p *driver.AppServicePlan) (*driver.AppServicePlan, error) {
	key := planKey(p.Subscription, p.ResourceGroup, p.Name)

	for {
		found, err := m.plans.Mutate(key, func(cur **driver.AppServicePlan) error {
			if err := checkPlanUpdate(*cur, p); err != nil {
				return err
			}

			*cur = p.Clone()

			return nil
		})
		if err != nil {
			return nil, err
		}

		// Created by someone else in between: replace it instead.
		if found || m.plans.SetIfAbsent(key, p.Clone()) {
			return p.Clone(), nil
		}
	}
}

// GetAppServicePlan returns one App Service plan scoped to the given
// subscription and resource group, or NotFound.
func (m *Mock) GetAppServicePlan(_ context.Context, subscription, resourceGroup, name string) (*driver.AppServicePlan, error) {
	p, ok := m.plans.Get(planKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "app service plan %s not found", name)
	}

	return p.Clone(), nil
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

		out = append(out, *p.Clone())
	}

	return out, nil
}

// PatchAppServicePlan applies a partial update to one App Service plan scoped
// to the given subscription and resource group, returning the stored result or
// NotFound. The read-modify-write and the checks in checkPlanUpdate (no OS
// change, a known SKU in the same plan family, a matching tier, a capacity in
// range) run under the store lock. A SKU name change re-derives the tier.
func (m *Mock) PatchAppServicePlan(
	_ context.Context, subscription, resourceGroup, name string, patch driver.AppServicePlanPatch,
) (*driver.AppServicePlan, error) {
	var out *driver.AppServicePlan

	found, err := m.plans.Mutate(planKey(subscription, resourceGroup, name), func(p **driver.AppServicePlan) error {
		next := (*p).Clone()
		applyPlanPatch(next, &patch)

		if err := checkPlanUpdate(*p, next); err != nil {
			return err
		}

		*p = next
		out = next.Clone()

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "app service plan %s not found", name)
	}

	if err != nil {
		return nil, err
	}

	return out, nil
}

func applyPlanPatch(p *driver.AppServicePlan, patch *driver.AppServicePlanPatch) {
	if patch.Kind != nil && *patch.Kind != "" {
		p.Kind = *patch.Kind
	}

	setIf(&p.Capacity, patch.Capacity)
	setIf(&p.Reserved, patch.Reserved)
	setIf(&p.PerSiteScaling, patch.PerSiteScaling)
	setIf(&p.ZoneRedundant, patch.ZoneRedundant)
	setIf(&p.MaximumElasticWorkerCount, patch.MaximumElasticWorkerCount)

	if patch.SKUName != nil && *patch.SKUName != "" && !strings.EqualFold(*patch.SKUName, p.SKUName) {
		p.SKUName = *patch.SKUName
		p.SKUTier = deriveSKUTier(p.SKUName)
	}

	if patch.SKUTier != nil && *patch.SKUTier != "" {
		p.SKUTier = canonicalSKUTier(p.SKUName, *patch.SKUTier)
	}

	if patch.Tags != nil {
		p.Tags = maps.Clone(patch.Tags)
	}
}

// setIf assigns *src to *dst when src is non-nil.
func setIf[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}

// knownPlanSKU matches the App Service plan SKU names a plan can be moved to
// and whose tier deriveSKUTier maps correctly: Free, Shared, Basic, Standard,
// Premium (v1/v2/v3), Isolated (v1/v2), Consumption, Elastic Premium and
// Workflow Standard.
var knownPlanSKU = regexp.MustCompile(
	`^(F1|D1|B[1-3]|S[1-3]|P[1-3]|P[1-3]V2|P[0-3]V3|I[1-3]|I[1-6]V2|Y1|EP[1-3]|WS[1-3])$`)

// maxPlanCapacity is the largest sku.capacity (instance count) of a dedicated
// tier, from the App Service limits (Azure subscription and service limits):
// Free and Shared 1, Basic 3, Standard 10, Premium 30, Isolated 100. Other
// tiers are not capped here.
var maxPlanCapacity = map[string]int{ //nolint:gochecknoglobals // lookup table
	tierFree: 1, tierShared: 1, tierBasic: 3, tierStandard: 10,
	tierPremium: 30, tierPremiumV2: 30, tierPremiumV3: 30,
	tierIsolated: 100, tierIsolatedV2: 100,
}

// checkPlanUpdate validates replacing plan cur with next (a PATCH or a
// re-PUT). Only what changes is checked, so a plan created with an unusual
// SKU can still be re-PUT unchanged.
func checkPlanUpdate(cur, next *driver.AppServicePlan) error {
	if err := checkPlanOS(cur, next); err != nil {
		return err
	}

	skuChanged := !strings.EqualFold(cur.SKUName, next.SKUName)

	if skuChanged {
		if err := checkPlanSKUMove(cur, next); err != nil {
			return err
		}
	}

	if skuChanged || !strings.EqualFold(cur.SKUTier, next.SKUTier) {
		if want := deriveSKUTier(next.SKUName); !strings.EqualFold(next.SKUTier, want) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The sku tier '%s' does not match sku name '%s' (tier '%s').", next.SKUTier, next.SKUName, want)
		}
	}

	if skuChanged || cur.Capacity != next.Capacity {
		return checkPlanCapacity(next)
	}

	return nil
}

// checkPlanOS refuses a change of the plan's OS: reserved (true for Linux), or a
// kind that moves between Linux and Windows. A plan without a kind says nothing
// about its OS.
func checkPlanOS(cur, next *driver.AppServicePlan) error {
	sameKind := cur.Kind == "" || next.Kind == "" || linuxKind(cur.Kind) == linuxKind(next.Kind)
	if cur.Reserved == next.Reserved && sameKind {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, driver.AzureReasonBadRequest,
		"You cannot change the OS hosting your app at this time. Please recreate your app with the desired OS.")
}

// fillReserved marks the Linux plans of a snapshot from before a plan had
// Reserved: only their kind names the OS.
func (m *Mock) fillReserved(plans json.RawMessage) error {
	if len(plans) == 0 {
		return nil
	}

	var saved map[string]struct{ Reserved *bool }
	if err := json.Unmarshal(plans, &saved); err != nil {
		return fmt.Errorf("functions: restore plans: %w", err)
	}

	for key, s := range saved {
		if s.Reserved != nil {
			continue
		}

		_, _ = m.plans.Mutate(key, func(p **driver.AppServicePlan) error {
			(*p).Reserved = linuxKind((*p).Kind)

			return nil
		})
	}

	return nil
}

// checkPlanSKUMove rejects an unknown SKU, and a move between the
// Consumption, Elastic Premium, Workflow Standard and dedicated families: a
// plan's hosting model is fixed at create.
func checkPlanSKUMove(cur, next *driver.AppServicePlan) error {
	if !knownPlanSKU.MatchString(strings.ToUpper(next.SKUName)) {
		return cerrors.Newf(cerrors.InvalidArgument, "The pricing tier '%s' is not allowed for this App Service plan.",
			next.SKUName)
	}

	from, to := planFamily(cur.SKUTier), planFamily(deriveSKUTier(next.SKUName))
	if from != to {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Cannot change the App Service plan from %s (%s) to %s (%s). Create a new plan instead.",
			cur.SKUName, cur.SKUTier, next.SKUName, deriveSKUTier(next.SKUName))
	}

	return nil
}

// checkPlanCapacity rejects an instance count below 1 or above the tier's
// maximum.
func checkPlanCapacity(p *driver.AppServicePlan) error {
	if p.Capacity < 1 {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid sku.capacity %d: it must be at least 1.", p.Capacity)
	}

	if limit, ok := maxPlanCapacity[p.SKUTier]; ok && p.Capacity > limit {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid sku.capacity %d: the %s tier allows at most %d instances.", p.Capacity, p.SKUTier, limit)
	}

	return nil
}

// planFamily groups plan tiers by hosting model.
func planFamily(tier string) string {
	switch {
	case strings.EqualFold(tier, tierDynamic):
		return tierDynamic
	case strings.EqualFold(tier, tierElasticPremium):
		return tierElasticPremium
	case strings.EqualFold(tier, tierWorkflowStandard):
		return tierWorkflowStandard
	default:
		return "Dedicated"
	}
}

// linuxKind reports whether a plan kind names a Linux plan ("linux",
// "functionapp,linux", ...).
func linuxKind(kind string) bool {
	return strings.Contains(strings.ToLower(kind), "linux")
}
