package vnet

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const typeNIC = "networkInterfaces"

// subResEffectiveNSGs is the POST action segment InterfacesClient.
// BeginListEffectiveNetworkSecurityGroups sends: .../networkInterfaces/{nic}/effectiveNetworkSecurityGroups.
const subResEffectiveNSGs = "effectiveNetworkSecurityGroups"

// subResIPConfigs is the read-only ipConfigurations child collection of a NIC
// (InterfaceIPConfigurationsClient List/Get).
const subResIPConfigs = "ipConfigurations"

// ARM JSON shapes for Microsoft.Network/networkInterfaces.

type nicRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties nicRequestProps   `json:"properties"`
}

type nicRequestProps struct {
	IPConfigurations     []nicIPConfigRequest `json:"ipConfigurations"`
	EnableIPForwarding   bool                 `json:"enableIPForwarding,omitempty"`
	NetworkSecurityGroup *armIDRef            `json:"networkSecurityGroup,omitempty"`
}

type nicIPConfigRequest struct {
	Name       string                  `json:"name"`
	Properties nicIPConfigRequestProps `json:"properties"`
}

type nicIPConfigRequestProps struct {
	PrivateIPAddress                string     `json:"privateIPAddress,omitempty"`
	PrivateIPAllocationMethod       string     `json:"privateIPAllocationMethod,omitempty"`
	Primary                         bool       `json:"primary,omitempty"`
	Subnet                          *armIDRef  `json:"subnet,omitempty"`
	PublicIPAddress                 *armIDRef  `json:"publicIPAddress,omitempty"`
	LoadBalancerBackendAddressPools []armIDRef `json:"loadBalancerBackendAddressPools,omitempty"`
	LoadBalancerInboundNatRules     []armIDRef `json:"loadBalancerInboundNatRules,omitempty"`
	ApplicationSecurityGroups       []armIDRef `json:"applicationSecurityGroups,omitempty"`
}

type armIDRef struct {
	ID string `json:"id"`
}

type nicResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	ETag       string            `json:"etag,omitempty"`
	Properties nicResponseProps  `json:"properties"`
}

type nicResponseProps struct {
	ProvisioningState    string                `json:"provisioningState"`
	ResourceGUID         string                `json:"resourceGuid,omitempty"`
	MACAddress           string                `json:"macAddress,omitempty"`
	EnableIPForwarding   bool                  `json:"enableIPForwarding"`
	IPConfigurations     []nicIPConfigResponse `json:"ipConfigurations"`
	NetworkSecurityGroup *armIDRef             `json:"networkSecurityGroup,omitempty"`
	VirtualMachine       *armIDRef             `json:"virtualMachine,omitempty"`
}

type nicIPConfigResponse struct {
	ID         string                   `json:"id,omitempty"`
	Name       string                   `json:"name"`
	Properties nicIPConfigResponseProps `json:"properties"`
}

type nicIPConfigResponseProps struct {
	ProvisioningState               string     `json:"provisioningState"`
	PrivateIPAddress                string     `json:"privateIPAddress,omitempty"`
	PrivateIPAllocationMethod       string     `json:"privateIPAllocationMethod"`
	Primary                         bool       `json:"primary"`
	Subnet                          *armIDRef  `json:"subnet,omitempty"`
	PublicIPAddress                 *armIDRef  `json:"publicIPAddress,omitempty"`
	LoadBalancerBackendAddressPools []armIDRef `json:"loadBalancerBackendAddressPools,omitempty"`
	LoadBalancerInboundNatRules     []armIDRef `json:"loadBalancerInboundNatRules,omitempty"`
	ApplicationSecurityGroups       []armIDRef `json:"applicationSecurityGroups,omitempty"`
}

type nicListResponse struct {
	Value []nicResponse `json:"value"`
}

// routeNIC dispatches Microsoft.Network/networkInterfaces requests. The
// networking driver serves NICs through the Azure-specific optional capability;
// a driver that doesn't implement it reports NotImplemented.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNIC(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	svc, ok := h.net.(netdriver.AzureNetworkInterfaces)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "network interfaces are not supported by this networking driver"))

		return
	}

	if rp.ResourceName == "" {
		h.listNICs(w, r, rp, svc)
		return
	}

	// InterfacesClient.BeginListEffectiveNetworkSecurityGroups: a POST action
	// on the NIC, not a nested collection: routed before the whole-NIC method
	// switch so it never falls through to createNIC/getNIC/deleteNIC.
	if strings.EqualFold(rp.SubResource, subResEffectiveNSGs) && rp.SubResourceName == "" {
		if r.Method != http.MethodPost {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return
		}

		h.listEffectiveNSGs(w, r, rp, svc)

		return
	}

	if strings.EqualFold(rp.SubResource, subResEffectiveRoutes) && rp.SubResourceName == "" {
		if r.Method != http.MethodPost {
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
			return
		}

		h.getEffectiveRouteTable(w, r, rp)

		return
	}

	if strings.EqualFold(rp.SubResource, subResIPConfigs) && r.Method == http.MethodGet {
		h.getNICIPConfigs(w, r, rp, svc)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createNIC(w, r, rp, svc)
	case http.MethodPatch:
		h.patchNIC(w, r, rp, svc)
	case http.MethodGet:
		h.getNIC(w, r, rp, svc)
	case http.MethodDelete:
		h.deleteNIC(w, r, rp, svc)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) createNIC(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req nicRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ipConfigs, err := buildIPConfigs(req.Properties.IPConfigurations)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	nsgID, err := netdriver.AzureReferenceID(givenID(req.Properties.NetworkSecurityGroup), "malformed networkSecurityGroup id")
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	cfg := netdriver.AzureNICConfig{
		Location:               req.Location,
		Tags:                   req.Tags,
		IPConfigs:              ipConfigs,
		IPForwarding:           req.Properties.EnableIPForwarding,
		NetworkSecurityGroupID: nsgID,
	}

	nic, err := svc.CreateOrUpdateNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName, cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r, toNICResponse(nic, rp))
}

// getNICIPConfigs serves GET .../networkInterfaces/{n}/ipConfigurations (the
// ipConfiguration list) and .../ipConfigurations/{name} (one item), projected
// from the NIC rather than echoing the whole NIC.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getNICIPConfigs(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	if rp.SubResourceName != "" {
		h.getNICIPConfig(w, r, rp)
		return
	}

	nic, err := svc.GetNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, struct {
		Value []nicIPConfigResponse `json:"value"`
	}{Value: toNICResponse(nic, rp).Properties.IPConfigurations})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getNICIPConfig(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	nic, err := findChild(r.Context(), h.net, rp.ResourceGroup, rp.ResourceName,
		func(l netdriver.AzureNetworkChildLookup, ctx context.Context, group, name string) (*netdriver.AzureNIC, error) {
			return l.FindAzureNICIPConfig(ctx, group, name, rp.SubResourceName)
		})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNICResponse(nic, rp).Properties.IPConfigurations[0])
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) getNIC(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	nic, err := svc.GetNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toNICResponse(nic, rp))
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) deleteNIC(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	if err := svc.DeleteNetworkInterface(r.Context(), rp.ResourceGroup, rp.ResourceName); err != nil {
		// A NIC attached to a VM: ARM answers 400 NicInUse, not the generic 409
		// WriteCErr would emit.
		if inUse, ok := cerrors.DetailOf[netdriver.AzureNICHolder](err); ok {
			nicID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNIC, rp.ResourceName)
			azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonNicInUse, "Network Interface "+nicID+
				" is used by existing resource "+inUse.VMID+". In order to delete the network interface, it must be"+
				" dissociated from the resource. To learn more, see aka.ms/deletenic."))

			return
		}

		azurearm.WriteCErr(w, err)

		return
	}

	writeAcceptedAsync(w, r, nil)
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) listNICs(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzureNetworkInterfaces,
) {
	// An empty ResourceGroup in the path means a subscription-wide list.
	nics, err := svc.ListNetworkInterfaces(r.Context(), rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := nicListResponse{Value: make([]nicResponse, 0, len(nics))}

	for i := range nics {
		scope := rp
		scope.ResourceGroup = nics[i].ResourceGroup
		scope.ResourceName = nics[i].Name
		out.Value = append(out.Value, toNICResponse(&nics[i], scope))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// givenID returns the id of an optional reference, or nil without one.
func givenID(ref *armIDRef) *string {
	if ref == nil {
		return nil
	}

	return &ref.ID
}

// buildIPConfigs maps the wire ipConfigurations to driver configs.
func buildIPConfigs(in []nicIPConfigRequest) ([]netdriver.AzureIPConfig, error) {
	out := make([]netdriver.AzureIPConfig, 0, len(in))

	for i := range in {
		p := in[i].Properties

		cfg := netdriver.AzureIPConfig{
			Name:                in[i].Name,
			PrivateIP:           p.PrivateIPAddress,
			AllocationMethod:    p.PrivateIPAllocationMethod,
			Primary:             p.Primary,
			LBBackendPoolIDs:    refIDs(p.LoadBalancerBackendAddressPools),
			LBInboundNatRuleIDs: refIDs(p.LoadBalancerInboundNatRules),
			ASGIDs:              refIDs(p.ApplicationSecurityGroups),
		}

		var err error

		if cfg.SubnetID, err = netdriver.AzureReferenceID(givenID(p.Subnet), `malformed subnet id ""`); err != nil {
			return nil, err
		}

		if cfg.PublicIPID, err = netdriver.AzureReferenceID(givenID(p.PublicIPAddress), `malformed public IP id ""`); err != nil {
			return nil, err
		}

		out = append(out, cfg)
	}

	return out, nil
}

// refIDs extracts the non-empty ARM resource ids from a slice of id references
// (an ipConfiguration's loadBalancerBackendAddressPools,
// loadBalancerInboundNatRules or applicationSecurityGroups), dropping empty
// references. It returns nil when
// none are present so an unassociated ipConfiguration carries no membership.
func refIDs(refs []armIDRef) []string {
	if len(refs) == 0 {
		return nil
	}

	out := make([]string, 0, len(refs))

	for i := range refs {
		if refs[i].ID != "" {
			out = append(out, refs[i].ID)
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// toIDRefs wraps ARM resource id strings back into id references for the wire
// response, the inverse of refIDs. It returns nil for an empty input so a
// reference-less field stays omitted.
func toIDRefs(ids []string) []armIDRef {
	if len(ids) == 0 {
		return nil
	}

	out := make([]armIDRef, 0, len(ids))
	for _, id := range ids {
		out = append(out, armIDRef{ID: id})
	}

	return out
}

// ipConfigResourceID builds the nested ARM resource id of one NIC
// ipConfiguration, used as the publicIPAddresses.ipConfiguration back-reference.
func ipConfigResourceID(sub, rg, nicName, configName string) string {
	return "/subscriptions/" + sub +
		"/resourceGroups/" + rg +
		"/providers/" + providerName + "/" + typeNIC +
		"/" + nicName + "/ipConfigurations/" + configName
}

//nolint:gocritic // rp is a request-scoped value
func toNICResponse(nic *netdriver.AzureNIC, rp azurearm.ResourcePath) nicResponse {
	out := nicResponse{
		ID:       azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeNIC, rp.ResourceName),
		Name:     rp.ResourceName,
		Type:     providerName + "/" + typeNIC,
		Location: nic.Location,
		Tags:     nic.Tags,
		ETag:     nic.ETag,
		Properties: nicResponseProps{
			ProvisioningState:  nic.ProvisioningState,
			ResourceGUID:       nic.ResourceGUID,
			MACAddress:         nic.MACAddress,
			EnableIPForwarding: nic.IPForwarding,
			IPConfigurations:   make([]nicIPConfigResponse, 0, len(nic.IPConfigs)),
		},
	}

	for i := range nic.IPConfigs {
		c := nic.IPConfigs[i]

		rc := nicIPConfigResponse{
			ID:   ipConfigResourceID(rp.Subscription, rp.ResourceGroup, rp.ResourceName, c.Name),
			Name: c.Name,
			Properties: nicIPConfigResponseProps{
				ProvisioningState:         "Succeeded",
				PrivateIPAddress:          c.PrivateIP,
				PrivateIPAllocationMethod: c.AllocationMethod,
				Primary:                   c.Primary,
			},
		}

		if c.SubnetID != "" {
			rc.Properties.Subnet = &armIDRef{ID: c.SubnetID}
		}

		if c.PublicIPID != "" {
			rc.Properties.PublicIPAddress = &armIDRef{ID: c.PublicIPID}
		}

		for _, poolID := range c.LBBackendPoolIDs {
			rc.Properties.LoadBalancerBackendAddressPools = append(
				rc.Properties.LoadBalancerBackendAddressPools, armIDRef{ID: poolID})
		}

		rc.Properties.LoadBalancerInboundNatRules = toIDRefs(c.LBInboundNatRuleIDs)

		for _, asgID := range c.ASGIDs {
			rc.Properties.ApplicationSecurityGroups = append(
				rc.Properties.ApplicationSecurityGroups, armIDRef{ID: asgID})
		}

		out.Properties.IPConfigurations = append(out.Properties.IPConfigurations, rc)
	}

	if nic.NetworkSecurityGroupID != "" {
		out.Properties.NetworkSecurityGroup = &armIDRef{ID: nic.NetworkSecurityGroupID}
	}

	if nic.VirtualMachineID != "" {
		out.Properties.VirtualMachine = &armIDRef{ID: nic.VirtualMachineID}
	}

	return out
}
