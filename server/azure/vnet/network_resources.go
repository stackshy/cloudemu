package vnet

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// networkWatcherCountLimitCode is ARM's 400 code for a second network watcher
// in one region of a subscription.
const networkWatcherCountLimitCode = "NetworkWatcherCountLimitReached"

// Properties every verbatim network resource reports read-only.
const (
	propProvisioningState = "provisioningState"
	propResourceGUID      = "resourceGuid"
	propPolicyDefinitions = "serviceEndpointPolicyDefinitions"
	propIPAddresses       = "ipAddresses"
	propName              = "name"
)

// netResourceReadOnly lists, per type, the read-only properties a client may
// echo back on a PUT; they are dropped before the resource is stored.
func netResourceReadOnly(resourceType string) []string {
	base := []string{propProvisioningState, propResourceGUID}

	switch resourceType {
	case netdriver.AzureTypeIPGroups:
		return append(base, "firewalls", "firewallPolicies")
	case netdriver.AzureTypeDdosProtectionPlans:
		return append(base, "virtualNetworks", "publicIPAddresses")
	case netdriver.AzureTypeVirtualWans:
		return append(base, "virtualHubs", "vpnSites")
	case netdriver.AzureTypeServiceEndpointPolicies:
		return append(base, "subnets", "kind")
	}

	return base
}

// netResourceHasGUID says whether ARM reports a resourceGuid for the type.
func netResourceHasGUID(resourceType string) bool {
	return resourceType == netdriver.AzureTypeDdosProtectionPlans ||
		resourceType == netdriver.AzureTypeServiceEndpointPolicies
}

func isNetResourceType(t string) bool {
	switch t {
	case netdriver.AzureTypeNetworkWatchers, netdriver.AzureTypeDdosProtectionPlans, netdriver.AzureTypeVirtualWans,
		netdriver.AzureTypeIPGroups, netdriver.AzureTypeServiceEndpointPolicies:
		return true
	}

	return false
}

type netResourceRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties map[string]any    `json:"properties"`
}

type netResourceResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Etag       string            `json:"etag,omitempty"`
	Properties map[string]any    `json:"properties"`
}

type netResourceListResponse struct {
	Value []netResourceResponse `json:"value"`
}

func (h *Handler) netResourceCap() (netdriver.AzureNetworkResources, bool) {
	svc, ok := h.net.(netdriver.AzureNetworkResources)

	return svc, ok
}

// routeNetResource serves the verbatim network resource types: PUT (201 on
// create, 200 on replace, via the handler's PUT writer), GET, PATCH
// UpdateTags, DELETE (200, or 204 when absent) and RG or subscription lists.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNetResource(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) bool {
	if !isNetResourceType(rp.ResourceType) {
		return false
	}

	svc, ok := h.netResourceCap()
	if !ok {
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented",
			rp.ResourceType+" are not supported by this networking driver")

		return true
	}

	if rp.ResourceName == "" {
		h.listNetResources(w, r, rp, svc)
		return true
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return true
	}

	switch r.Method {
	case http.MethodPut:
		h.putNetResource(w, r, rp, svc)
	case http.MethodPatch:
		h.patchNetResource(w, r, rp, svc)
	case http.MethodGet:
		res, err := svc.GetAzureNetworkResource(r.Context(), rp.ResourceType, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return true
		}

		azurearm.WriteJSON(w, http.StatusOK, netResourceResponseFrom(&res, rp))
	case http.MethodDelete:
		err := svc.DeleteAzureNetworkResource(r.Context(), rp.ResourceType, rp.ResourceGroup, rp.ResourceName)
		writeDeleteResult(w, r, rp, err)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}

	return true
}

// writeDeleteResult answers a delete the way the Network resource provider
// does: 202 with an operation to poll when it removed the resource, 204 when
// there was nothing to remove.
//
//nolint:gocritic // rp is a request-scoped value
func writeDeleteResult(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, err error) {
	switch {
	case err == nil:
		writeAcceptedAsync(w, r, rp.Subscription, idgen.UUID(), nil)
	case cerrors.IsNotFound(err):
		w.WriteHeader(http.StatusNoContent)
	default:
		azurearm.WriteCErr(w, err)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) putNetResource(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkResources,
) {
	if rp.ResourceGroup == "" {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "missing resourceGroups segment")
		return
	}

	var req netResourceRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	props := req.Properties
	for _, k := range netResourceReadOnly(rp.ResourceType) {
		delete(props, k)
	}

	stored, _, err := svc.PutAzureNetworkResource(r.Context(), netdriver.AzureNetworkResource{
		Type:          rp.ResourceType,
		Name:          rp.ResourceName,
		ResourceGroup: rp.ResourceGroup,
		Location:      orDefault(req.Location, defaultLoc),
		Tags:          req.Tags,
		Properties:    props,
	})
	if err != nil {
		writeNetResourceErr(w, rp.ResourceType, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, netResourceResponseFrom(&stored, rp))
}

// writeNetResourceErr maps a put failure: the per-region network watcher
// limit has its own ARM code.
func writeNetResourceErr(w http.ResponseWriter, resourceType string, err error) {
	if resourceType == netdriver.AzureTypeNetworkWatchers && cerrors.GetCode(err) == cerrors.ResourceExhausted {
		azurearm.WriteError(w, http.StatusBadRequest, networkWatcherCountLimitCode, cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// patchNetResource applies an UpdateTags PATCH: the body's tags replace the
// stored set, everything else is kept. The provider replaces the tags in one
// step.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchNetResource(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkResources,
) {
	var lookupErr error

	stored, ok := patchKeyed(w, r, h, rp, rp.ResourceType,
		func() (netdriver.AzureNetworkResource, bool) {
			res, err := svc.GetAzureNetworkResource(r.Context(), rp.ResourceType, rp.ResourceGroup, rp.ResourceName)
			if err != nil {
				lookupErr = err
			}

			return res, err == nil
		},
		func() {
			if lookupErr == nil {
				lookupErr = cerrors.Newf(cerrors.NotFound, "%s %q not found", rp.ResourceType, rp.ResourceName)
			}

			azurearm.WriteCErr(w, lookupErr)
		})
	if ok {
		azurearm.WriteJSON(w, http.StatusOK, netResourceResponseFrom(&stored, rp))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) listNetResources(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkResources,
) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	items := svc.ListAzureNetworkResources(r.Context(), rp.ResourceType, rp.ResourceGroup)
	out := netResourceListResponse{Value: make([]netResourceResponse, 0, len(items))}

	for i := range items {
		scope := rp
		scope.ResourceGroup = items[i].ResourceGroup
		scope.ResourceName = items[i].Name
		out.Value = append(out.Value, netResourceResponseFrom(&items[i], scope))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// netResourceResponseFrom renders a stored resource: its verbatim properties
// plus provisioningState, the resourceGuid where the type has one, and the ids
// of service endpoint policy definitions.
//
//nolint:gocritic // rp is a request-scoped value
func netResourceResponseFrom(res *netdriver.AzureNetworkResource, rp azurearm.ResourcePath) netResourceResponse {
	id := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, res.Type, rp.ResourceName)

	props := make(map[string]any, len(res.Properties)+2) //nolint:mnd // provisioningState and resourceGuid
	for k, v := range res.Properties {
		props[k] = v
	}

	props[propProvisioningState] = provisioningSucceeded

	if netResourceHasGUID(res.Type) {
		props[propResourceGUID] = res.ResourceGUID
	}

	switch res.Type {
	case netdriver.AzureTypeServiceEndpointPolicies:
		props[propPolicyDefinitions] = stampPolicyDefinitions(id, props[propPolicyDefinitions])
	case netdriver.AzureTypeIPGroups:
		if _, ok := props[propIPAddresses]; !ok {
			props[propIPAddresses] = []any{}
		}

		props["firewalls"] = []any{}
		props["firewallPolicies"] = []any{}
	}

	tags := res.Tags
	if len(tags) == 0 {
		tags = nil
	}

	return netResourceResponse{
		ID:         id,
		Name:       rp.ResourceName,
		Type:       providerName + "/" + res.Type,
		Location:   orDefault(res.Location, defaultLoc),
		Tags:       tags,
		Etag:       etagOf(id),
		Properties: props,
	}
}

// stampPolicyDefinitions gives each inline service endpoint policy
// definition its ARM id, type and provisioningState.
func stampPolicyDefinitions(policyID string, v any) []any {
	defs, _ := v.([]any)
	out := make([]any, 0, len(defs))

	for _, raw := range defs {
		def, _ := raw.(map[string]any)
		name, _ := def[propName].(string)

		inner, _ := def["properties"].(map[string]any)
		innerOut := make(map[string]any, len(inner)+1)

		for k, val := range inner {
			innerOut[k] = val
		}

		innerOut[propProvisioningState] = provisioningSucceeded

		out = append(out, map[string]any{
			"id":         policyID + "/" + propPolicyDefinitions + "/" + name,
			propName:     name,
			"type":       providerName + "/serviceEndpointPolicies/" + propPolicyDefinitions,
			"properties": innerOut,
		})
	}

	return out
}

// purgeNetResources deletes every verbatim network resource of the resource
// group, part of the PurgeResourceGroup cascade.
func (h *Handler) purgeNetResources(ctx context.Context, resourceGroup string) {
	svc, ok := h.netResourceCap()
	if !ok {
		return
	}

	for _, t := range []string{
		netdriver.AzureTypeNetworkWatchers, netdriver.AzureTypeDdosProtectionPlans, netdriver.AzureTypeVirtualWans,
		netdriver.AzureTypeIPGroups, netdriver.AzureTypeServiceEndpointPolicies,
	} {
		for _, res := range svc.ListAzureNetworkResources(ctx, t, resourceGroup) {
			_ = svc.DeleteAzureNetworkResource(ctx, t, res.ResourceGroup, res.Name)
		}
	}
}
