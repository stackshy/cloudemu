package loadbalancer

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// azureLB returns the native Azure load-balancer store if the driver implements
// it (the Azure provider does).
func (h *Handler) azureLB() (lbdriver.AzureLoadBalancers, bool) {
	az, ok := h.lb.(lbdriver.AzureLoadBalancers)

	return az, ok
}

// createOrUpdateLoadBalancer handles PUT .../loadBalancers/{name}. The whole
// nested load balancer arrives in one body and fully REPLACES the stored state,
// so any frontend / pool / rule / probe left out of a collection the body sends
// is removed. A child collection the body leaves out entirely is kept, which
// is what lets azurerm_lb, whose PUT carries only frontends, coexist with the
// separate azurerm_lb_backend_address_pool / _probe / _rule resources,
// matching ARM's CreateOrUpdate semantics (no stale-child accumulation).
//
// LoadBalancers.CreateOrUpdate is an LRO in the SDK; returning 200 with the
// fully-provisioned body (ProvisioningState=Succeeded) completes the poller on
// the first response.
func (h *Handler) createOrUpdateLoadBalancer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body loadBalancerJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	az, ok := h.azureLB()
	if !ok {
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented",
			"load balancers are not supported by this driver")

		return
	}

	azLB := buildAzureLB(&body)

	if prev, gerr := az.GetAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName); gerr == nil {
		keepOmittedChildren(body.Properties, &azLB, prev)
	}

	if verr := validateAzureLB(&azLB); verr != nil {
		azurearm.WriteCErr(w, verr)
		return
	}

	stored, err := az.CreateOrUpdateAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName, azLB)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Keep a minimal cross-cloud LB record so resource discovery still sees the
	// load balancer; its rich shape lives in the native store.
	h.syncGenericLB(r.Context(), rp.ResourceGroup, rp.ResourceName, &body)

	azurearm.WriteJSON(w, http.StatusOK, toLBJSON(rp, stored, h.poolMembers(r.Context(), rp.Subscription)))
}

func (h *Handler) getLoadBalancer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	az, ok := h.azureLB()
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "load balancer not found")
		return
	}

	stored, err := az.GetAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toLBJSON(rp, stored, h.poolMembers(r.Context(), rp.Subscription)))
}

// updateLoadBalancerTags handles PATCH .../loadBalancers/{name}:
// LoadBalancers.UpdateTags. Real armnetwork UpdateTags REPLACES the tag
// collection wholesale (it does not merge; an omitted existing key is
// dropped), matching every other Microsoft.Network UpdateTags handler in this
// server (see server/azure/vnet/network_updatetags.go); every child of the
// load balancer is left untouched. A request body with the tags field
// entirely omitted (nil map, as opposed to an explicit empty object) is a
// no-op. Returns 200 with the updated load balancer, matching the SDK's
// synchronous UpdateTags.
func (h *Handler) updateLoadBalancerTags(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body loadBalancerJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	az, ok := h.azureLB()
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "load balancer not found")
		return
	}

	stored, err := az.GetAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	replaced := *stored
	if body.Tags != nil {
		replaced.Tags = stripInternalTags(body.Tags)
	}

	updated, err := az.CreateOrUpdateAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName, replaced)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toLBJSON(rp, updated, h.poolMembers(r.Context(), rp.Subscription)))
}

// deleteLoadBalancer removes the load balancer from both the native store and
// the cross-cloud record. LoadBalancers.Delete is an LRO; a 200 with empty body
// completes the poller.
func (h *Handler) deleteLoadBalancer(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	az, ok := h.azureLB()
	if !ok {
		azurearm.WriteError(w, http.StatusNotFound, "NotFound", "load balancer not found")
		return
	}

	if nic := h.nicUsingLB(r.Context(), rp); nic != "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InUseLoadBalancerCannotBeDeleted",
			"Load balancer "+rp.ResourceName+" is in use by network interface "+nic+
				" through a backend address pool. Remove the association before deleting the load balancer.")

		return
	}

	if derr := az.DeleteAzureLoadBalancer(r.Context(), rp.ResourceGroup, rp.ResourceName); derr != nil {
		azurearm.WriteCErr(w, derr)
		return
	}

	if lb, ferr := h.findGenericLB(r.Context(), rp.ResourceName); ferr == nil {
		_ = h.lb.DeleteLoadBalancer(r.Context(), lb.ARN)
	}

	w.WriteHeader(http.StatusOK)
}

// nicUsingLB returns the name of a network interface whose ipConfiguration
// still references a backend address pool of the load balancer, or "" when none
// does (or no NIC resolver is wired).
func (h *Handler) nicUsingLB(ctx context.Context, rp *azurearm.ResourcePath) string {
	if h.nics == nil {
		return ""
	}

	nics, err := h.nics.ListNetworkInterfaces(ctx, "")
	if err != nil {
		return ""
	}

	prefix := strings.ToLower(azurearm.BuildResourceID(
		rp.Subscription, rp.ResourceGroup, providerName, typeLBs, rp.ResourceName)) + "/"

	for i := range nics {
		for j := range nics[i].IPConfigs {
			for _, poolID := range nics[i].IPConfigs[j].LBBackendPoolIDs {
				if strings.HasPrefix(strings.ToLower(poolID), prefix) {
					return nics[i].Name
				}
			}
		}
	}

	return ""
}

// PurgePhase orders this purger in the resource-group cascade: load balancers
// reference public IPs and subnets, so they go before the virtual network
// purge.
func (*Handler) PurgePhase() int { return resourcegroups.PhaseNetworkConsumers }

// PurgeResourceGroup deletes every load balancer stored under the given resource
// group, backing the resource-group cascade delete: an RG is a pure container,
// so removing it must remove the load balancers created under it rather than
// leaving them as globally addressable orphans. Load balancers are stored
// resource-group-natively (keyed by resourceGroup+name), so ListAzureLoadBalancers
// already scopes to the group. Each delete also drops the minimal cross-cloud
// discovery record, mirroring deleteLoadBalancer. Best-effort: a single failure
// is returned but does not stop the remaining teardown. The subscription is
// unused (the emulator is single-estate).
func (h *Handler) PurgeResourceGroup(ctx context.Context, _, resourceGroup string) error {
	az, ok := h.azureLB()
	if !ok {
		return nil
	}

	lbs, err := az.ListAzureLoadBalancers(ctx, resourceGroup)
	if err != nil {
		return err
	}

	var firstErr error

	for i := range lbs {
		if derr := az.DeleteAzureLoadBalancer(ctx, lbs[i].ResourceGroup, lbs[i].Name); derr != nil && firstErr == nil {
			firstErr = derr
		}

		if generic, ferr := h.findGenericLB(ctx, lbs[i].Name); ferr == nil {
			_ = h.lb.DeleteLoadBalancer(ctx, generic.ARN)
		}
	}

	return firstErr
}

func (h *Handler) listLoadBalancers(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	az, ok := h.azureLB()
	if !ok {
		azurearm.WriteJSON(w, http.StatusOK, lbListResult{Value: []loadBalancerJSON{}})
		return
	}

	stored, err := az.ListAzureLoadBalancers(r.Context(), rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	members := h.poolMembers(r.Context(), rp.Subscription)

	out := lbListResult{Value: make([]loadBalancerJSON, 0, len(stored))}

	for i := range stored {
		scope := *rp
		scope.ResourceGroup = stored[i].ResourceGroup
		scope.ResourceName = stored[i].Name
		out.Value = append(out.Value, toLBJSON(&scope, &stored[i], members))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// --- request → native model ---

// buildAzureLB maps the ARM request body to the native store model, preserving
// every frontend/pool/rule/probe name and each rule's independent ports and
// child references verbatim.
func buildAzureLB(body *loadBalancerJSON) lbdriver.AzureLoadBalancer {
	lb := lbdriver.AzureLoadBalancer{
		Location: firstNonEmpty(body.Location, defaultLBLocation),
		SKUName:  defaultSKUName,
		SKUTier:  defaultSKUTier,
		Tags:     stripInternalTags(body.Tags),
	}

	if body.SKU != nil {
		lb.SKUName = firstNonEmpty(body.SKU.Name, defaultSKUName)
		lb.SKUTier = firstNonEmpty(body.SKU.Tier, defaultSKUTier)
	}

	if body.Properties == nil {
		return lb
	}

	lb.Frontends = buildFrontends(body.Properties.FrontendIPConfigurations)
	lb.BackendPools = buildPools(body.Properties.BackendAddressPools)
	lb.Probes = buildProbes(body.Properties.Probes)
	lb.Rules = buildRules(body.Properties.LoadBalancingRules)
	lb.NatRules = buildNatRules(body.Properties.InboundNatRules)
	lb.NatPools = buildNatPools(body.Properties.InboundNatPools)
	lb.OutboundRules = buildOutboundRules(body.Properties.OutboundRules)

	return lb
}

func buildFrontends(in []frontendIPJSON) []lbdriver.AzureLBFrontend {
	out := make([]lbdriver.AzureLBFrontend, 0, len(in))

	for i := range in {
		fe := lbdriver.AzureLBFrontend{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			fe.PrivateIPAddress = p.PrivateIPAddress
			fe.AllocationMethod = p.PrivateIPAllocationMethod

			if p.Subnet != nil {
				fe.SubnetID = p.Subnet.ID
			}

			if p.PublicIPAddress != nil {
				fe.PublicIPID = p.PublicIPAddress.ID
			}
		}

		out = append(out, fe)
	}

	return out
}

func buildPools(in []backendPoolJSON) []string {
	out := make([]string, 0, len(in))

	for i := range in {
		if in[i].Name != "" {
			out = append(out, in[i].Name)
		}
	}

	return out
}

func buildProbes(in []probeJSON) []lbdriver.AzureLBProbe {
	out := make([]lbdriver.AzureLBProbe, 0, len(in))

	for i := range in {
		pr := lbdriver.AzureLBProbe{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			pr.Protocol = p.Protocol
			pr.Port = int(p.Port)
			pr.RequestPath = p.RequestPath
			pr.IntervalInSeconds = int(p.IntervalInSeconds)
			pr.NumberOfProbes = int(p.NumberOfProbes)
			pr.ProbeThreshold = int(p.ProbeThreshold)
		}

		if pr.IntervalInSeconds == 0 {
			pr.IntervalInSeconds = defaultProbeIntervalSec
		}

		if pr.NumberOfProbes == 0 {
			pr.NumberOfProbes = defaultProbeCount
		}

		if pr.ProbeThreshold == 0 {
			pr.ProbeThreshold = defaultProbeThreshold
		}

		out = append(out, pr)
	}

	return out
}

func buildRules(in []loadBalancingRuleJSON) []lbdriver.AzureLBRule {
	out := make([]lbdriver.AzureLBRule, 0, len(in))

	for i := range in {
		rule := lbdriver.AzureLBRule{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			rule.Protocol = firstNonEmpty(p.Protocol, protocolTCP)
			rule.FrontendPort = int(p.FrontendPort)
			rule.BackendPort = int(p.BackendPort)

			if rule.BackendPort == 0 {
				rule.BackendPort = rule.FrontendPort
			}

			rule.FrontendName = lastPathSegment(refID(p.FrontendIPConfiguration))
			rule.BackendPoolName = lastPathSegment(refID(p.BackendAddressPool))
			rule.ProbeName = lastPathSegment(refID(p.Probe))
			rule.IdleTimeoutMin = int(p.IdleTimeoutInMinutes)
			rule.LoadDistribution = p.LoadDistribution

			if p.EnableFloatingIP != nil {
				rule.EnableFloatingIP = *p.EnableFloatingIP
			}

			if p.DisableOutboundSnat != nil {
				rule.DisableOutboundSnat = *p.DisableOutboundSnat
			}
		}

		if rule.IdleTimeoutMin == 0 {
			rule.IdleTimeoutMin = defaultIdleTimeoutMin
		}

		if rule.LoadDistribution == "" {
			rule.LoadDistribution = defaultLoadDistribution
		}

		out = append(out, rule)
	}

	return out
}

func buildNatRules(in []inboundNatRuleJSON) []lbdriver.AzureLBNatRule {
	out := make([]lbdriver.AzureLBNatRule, 0, len(in))

	for i := range in {
		rule := lbdriver.AzureLBNatRule{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			rule.Protocol = firstNonEmpty(p.Protocol, protocolTCP)
			rule.FrontendPort = int(p.FrontendPort)
			rule.BackendPort = int(p.BackendPort)

			if rule.BackendPort == 0 {
				rule.BackendPort = rule.FrontendPort
			}

			rule.FrontendName = lastPathSegment(refID(p.FrontendIPConfiguration))
			rule.IdleTimeoutMin = int(p.IdleTimeoutInMinutes)

			if p.EnableFloatingIP != nil {
				rule.EnableFloatingIP = *p.EnableFloatingIP
			}
		}

		if rule.IdleTimeoutMin == 0 {
			rule.IdleTimeoutMin = defaultIdleTimeoutMin
		}

		out = append(out, rule)
	}

	return out
}

func buildNatPools(in []inboundNatPoolJSON) []lbdriver.AzureLBNatPool {
	out := make([]lbdriver.AzureLBNatPool, 0, len(in))

	for i := range in {
		pool := lbdriver.AzureLBNatPool{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			pool.Protocol = firstNonEmpty(p.Protocol, protocolTCP)
			pool.FrontendPortRangeStart = int(p.FrontendPortRangeStart)
			pool.FrontendPortRangeEnd = int(p.FrontendPortRangeEnd)
			pool.BackendPort = int(p.BackendPort)
			pool.FrontendName = lastPathSegment(refID(p.FrontendIPConfiguration))
		}

		out = append(out, pool)
	}

	return out
}

func buildOutboundRules(in []outboundRuleJSON) []lbdriver.AzureLBOutboundRule {
	out := make([]lbdriver.AzureLBOutboundRule, 0, len(in))

	for i := range in {
		rule := lbdriver.AzureLBOutboundRule{Name: in[i].Name}

		if p := in[i].Properties; p != nil {
			rule.Protocol = firstNonEmpty(p.Protocol, protocolTCP)
			rule.BackendPoolName = lastPathSegment(refID(p.BackendAddressPool))
			rule.AllocatedOutboundPorts = int(p.AllocatedOutboundPorts)
			rule.IdleTimeoutMin = int(p.IdleTimeoutInMinutes)

			for j := range p.FrontendIPConfigurations {
				fe := lastPathSegment(p.FrontendIPConfigurations[j].ID)
				if fe != "" {
					rule.FrontendNames = append(rule.FrontendNames, fe)
				}
			}
		}

		out = append(out, rule)
	}

	return out
}

// --- native model → response ---

// toLBJSON reconstructs the nested ARM load balancer body from the stored
// native model, stamping ids, etags and terminal provisioning states. members
// maps a backend pool's ARM id to the ipConfigurations that joined it (nil when
// membership projection is unavailable).
func toLBJSON(rp *azurearm.ResourcePath, lb *lbdriver.AzureLoadBalancer, members map[string][]string) loadBalancerJSON {
	lbID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeLBs, rp.ResourceName)

	props := &loadBalancerProps{
		ProvisioningState:        provisioningStateSucceeded,
		FrontendIPConfigurations: frontendsJSON(lbID, lb.Frontends),
		BackendAddressPools:      poolsJSON(lbID, lb.BackendPools, members),
		Probes:                   probesJSON(lbID, lb.Probes),
		LoadBalancingRules:       rulesJSON(lbID, lb.Rules),
		InboundNatRules:          natRulesJSON(lbID, lb.NatRules),
		InboundNatPools:          natPoolsJSON(lbID, lb.NatPools),
		OutboundRules:            outboundRulesJSON(lbID, lb.OutboundRules),
	}

	return loadBalancerJSON{
		ID:         lbID,
		Name:       rp.ResourceName,
		Type:       lbResourceType,
		Location:   firstNonEmpty(lb.Location, defaultLBLocation),
		Etag:       weakETag(lbID),
		SKU:        &lbSKU{Name: firstNonEmpty(lb.SKUName, defaultSKUName), Tier: firstNonEmpty(lb.SKUTier, defaultSKUTier)},
		Tags:       lb.Tags,
		Properties: props,
	}
}

func frontendsJSON(lbID string, in []lbdriver.AzureLBFrontend) []frontendIPJSON {
	out := make([]frontendIPJSON, 0, len(in))

	for i := range in {
		fe := in[i]
		id := lbID + "/frontendIPConfigurations/" + fe.Name
		p := &frontendIPProps{
			PrivateIPAddress:          fe.PrivateIPAddress,
			PrivateIPAllocationMethod: fe.AllocationMethod,
			ProvisioningState:         provisioningStateSucceeded,
		}

		if fe.SubnetID != "" {
			p.Subnet = &subResource{ID: fe.SubnetID}
		}

		if fe.PublicIPID != "" {
			p.PublicIPAddress = &subResource{ID: fe.PublicIPID}
		}

		out = append(out, frontendIPJSON{
			ID: id, Name: fe.Name, Type: feResourceType, Etag: weakETag(id), Properties: p,
		})
	}

	return out
}

func poolsJSON(lbID string, names []string, members map[string][]string) []backendPoolJSON {
	out := make([]backendPoolJSON, 0, len(names))

	for _, name := range names {
		id := lbID + "/backendAddressPools/" + name
		props := &backendPoolProps{ProvisioningState: provisioningStateSucceeded}

		for _, ipCfgID := range members[strings.ToLower(id)] {
			props.BackendIPConfigurations = append(props.BackendIPConfigurations, subResource{ID: ipCfgID})
		}

		out = append(out, backendPoolJSON{
			ID: id, Name: name, Type: poolResourceType, Etag: weakETag(id),
			Properties: props,
		})
	}

	return out
}

func probesJSON(lbID string, in []lbdriver.AzureLBProbe) []probeJSON {
	out := make([]probeJSON, 0, len(in))

	for i := range in {
		pr := in[i]
		id := lbID + "/probes/" + pr.Name
		out = append(out, probeJSON{
			ID: id, Name: pr.Name, Type: probeResourceType, Etag: weakETag(id),
			Properties: &probeProps{
				Protocol:          pr.Protocol,
				Port:              i32(pr.Port),
				RequestPath:       pr.RequestPath,
				IntervalInSeconds: i32(pr.IntervalInSeconds),
				NumberOfProbes:    i32(pr.NumberOfProbes),
				ProbeThreshold:    i32(pr.ProbeThreshold),
				ProvisioningState: provisioningStateSucceeded,
			},
		})
	}

	return out
}

func rulesJSON(lbID string, in []lbdriver.AzureLBRule) []loadBalancingRuleJSON {
	out := make([]loadBalancingRuleJSON, 0, len(in))

	for i := range in {
		rule := in[i]
		id := lbID + "/loadBalancingRules/" + rule.Name
		p := &loadBalancingRuleProps{
			Protocol:             firstNonEmpty(rule.Protocol, protocolTCP),
			FrontendPort:         i32(rule.FrontendPort),
			BackendPort:          i32(rule.BackendPort),
			IdleTimeoutInMinutes: i32(rule.IdleTimeoutMin),
			LoadDistribution:     rule.LoadDistribution,
			EnableFloatingIP:     &rule.EnableFloatingIP,
			DisableOutboundSnat:  &rule.DisableOutboundSnat,
			ProvisioningState:    provisioningStateSucceeded,
		}

		if rule.FrontendName != "" {
			p.FrontendIPConfiguration = &subResource{ID: lbID + "/frontendIPConfigurations/" + rule.FrontendName}
		}

		if rule.BackendPoolName != "" {
			p.BackendAddressPool = &subResource{ID: lbID + "/backendAddressPools/" + rule.BackendPoolName}
		}

		if rule.ProbeName != "" {
			p.Probe = &subResource{ID: lbID + "/probes/" + rule.ProbeName}
		}

		out = append(out, loadBalancingRuleJSON{
			ID: id, Name: rule.Name, Type: ruleResourceType, Etag: weakETag(id), Properties: p,
		})
	}

	return out
}

func natRulesJSON(lbID string, in []lbdriver.AzureLBNatRule) []inboundNatRuleJSON {
	out := make([]inboundNatRuleJSON, 0, len(in))

	for i := range in {
		rule := in[i]
		id := lbID + "/inboundNatRules/" + rule.Name
		p := &inboundNatRuleProps{
			Protocol:             firstNonEmpty(rule.Protocol, protocolTCP),
			FrontendPort:         i32(rule.FrontendPort),
			BackendPort:          i32(rule.BackendPort),
			IdleTimeoutInMinutes: i32(rule.IdleTimeoutMin),
			EnableFloatingIP:     &rule.EnableFloatingIP,
			ProvisioningState:    provisioningStateSucceeded,
		}

		if rule.FrontendName != "" {
			p.FrontendIPConfiguration = &subResource{ID: lbID + "/frontendIPConfigurations/" + rule.FrontendName}
		}

		out = append(out, inboundNatRuleJSON{
			ID: id, Name: rule.Name, Type: natRuleResourceType, Etag: weakETag(id), Properties: p,
		})
	}

	return out
}

func natPoolsJSON(lbID string, in []lbdriver.AzureLBNatPool) []inboundNatPoolJSON {
	out := make([]inboundNatPoolJSON, 0, len(in))

	for i := range in {
		pool := in[i]
		id := lbID + "/inboundNatPools/" + pool.Name
		p := &inboundNatPoolProps{
			Protocol:               firstNonEmpty(pool.Protocol, protocolTCP),
			FrontendPortRangeStart: i32(pool.FrontendPortRangeStart),
			FrontendPortRangeEnd:   i32(pool.FrontendPortRangeEnd),
			BackendPort:            i32(pool.BackendPort),
			ProvisioningState:      provisioningStateSucceeded,
		}

		if pool.FrontendName != "" {
			p.FrontendIPConfiguration = &subResource{ID: lbID + "/frontendIPConfigurations/" + pool.FrontendName}
		}

		out = append(out, inboundNatPoolJSON{
			ID: id, Name: pool.Name, Type: natPoolResourceType, Etag: weakETag(id), Properties: p,
		})
	}

	return out
}

func outboundRulesJSON(lbID string, in []lbdriver.AzureLBOutboundRule) []outboundRuleJSON {
	out := make([]outboundRuleJSON, 0, len(in))

	for i := range in {
		rule := in[i]
		id := lbID + "/outboundRules/" + rule.Name
		p := &outboundRuleProps{
			Protocol:               firstNonEmpty(rule.Protocol, protocolTCP),
			AllocatedOutboundPorts: i32(rule.AllocatedOutboundPorts),
			IdleTimeoutInMinutes:   i32(rule.IdleTimeoutMin),
			ProvisioningState:      provisioningStateSucceeded,
		}

		if rule.BackendPoolName != "" {
			p.BackendAddressPool = &subResource{ID: lbID + "/backendAddressPools/" + rule.BackendPoolName}
		}

		for _, fe := range rule.FrontendNames {
			p.FrontendIPConfigurations = append(p.FrontendIPConfigurations,
				subResource{ID: lbID + "/frontendIPConfigurations/" + fe})
		}

		out = append(out, outboundRuleJSON{
			ID: id, Name: rule.Name, Type: outboundRuleResourceType, Etag: weakETag(id), Properties: p,
		})
	}

	return out
}

// --- cross-cloud (discovery) sync ---

// syncGenericLB ensures a minimal cross-cloud LB record exists for name so
// resource discovery can still enumerate the load balancer.
func (h *Handler) syncGenericLB(ctx context.Context, resourceGroup, name string, body *loadBalancerJSON) {
	if _, err := h.findGenericLB(ctx, name); err == nil {
		return
	}

	_, _ = h.lb.CreateLoadBalancer(ctx, lbdriver.LBConfig{
		Name:          name,
		ResourceGroup: resourceGroup,
		Type:          "network",
		Scheme:        schemeFromBody(body),
		Tags:          stripInternalTags(body.Tags),
	})
}

// findGenericLB resolves the cross-cloud LB record by its user-assigned name.
func (h *Handler) findGenericLB(ctx context.Context, name string) (*lbdriver.LBInfo, error) {
	lbs, err := h.lb.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range lbs {
		if strings.EqualFold(lbs[i].Name, name) {
			return &lbs[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "load balancer %q not found", name)
}

// --- helpers ---

// weakETag wraps a stable etag in the weak-validator form (W/"...") ARM uses
// for load-balancer resources.
func weakETag(id string) string {
	return azurearm.WeakETag(id)
}

// schemeFromBody infers the cross-cloud scheme from the request body. An Azure
// load balancer is internal unless a public frontend is present.
func schemeFromBody(body *loadBalancerJSON) string {
	if body.Properties != nil {
		for _, fe := range body.Properties.FrontendIPConfigurations {
			if fe.Properties != nil && fe.Properties.PublicIPAddress != nil {
				return "internet-facing"
			}
		}
	}

	return "internal"
}

// stripInternalTags removes cloudemu-internal bookkeeping tags before echoing
// tags back to the caller.
func stripInternalTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))

	for k, v := range in {
		if strings.HasPrefix(k, "cloudemu:") {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// refID returns the id of a sub-resource reference, or "" if nil.
func refID(ref *subResource) string {
	if ref == nil {
		return ""
	}

	return ref.ID
}

// lastPathSegment returns the trailing segment of an ARM resource id.
func lastPathSegment(id string) string {
	id = strings.TrimRight(id, "/")
	if idx := strings.LastIndexByte(id, '/'); idx >= 0 {
		return id[idx+1:]
	}

	return id
}

// firstNonEmpty returns a if non-empty, otherwise b.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

// i32 narrows a small, non-negative load-balancer config value (port, interval,
// probe count, timeout) to the int32 the ARM wire types use.
//
//nolint:gosec // G115: these are small, non-negative port/interval/count/timeout inputs
func i32(n int) int32 {
	return int32(n)
}

// keepOmittedChildren carries over, on an update, each child collection the
// PUT body leaves out entirely (JSON key absent), so only a collection the
// caller sends, even an empty one, replaces what is stored.
func keepOmittedChildren(props *loadBalancerProps, next, prev *lbdriver.AzureLoadBalancer) {
	if props == nil {
		props = &loadBalancerProps{}
	}

	if props.FrontendIPConfigurations == nil {
		next.Frontends = prev.Frontends
	}

	if props.BackendAddressPools == nil {
		next.BackendPools = prev.BackendPools
	}

	if props.LoadBalancingRules == nil {
		next.Rules = prev.Rules
	}

	if props.Probes == nil {
		next.Probes = prev.Probes
	}

	if props.InboundNatRules == nil {
		next.NatRules = prev.NatRules
	}

	if props.InboundNatPools == nil {
		next.NatPools = prev.NatPools
	}

	if props.OutboundRules == nil {
		next.OutboundRules = prev.OutboundRules
	}
}
