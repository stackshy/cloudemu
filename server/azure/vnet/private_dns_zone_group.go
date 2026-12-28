package vnet

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// subResDNSZoneGroups is the privateDnsZoneGroups child of a private endpoint
// (PrivateDNSZoneGroupsClient).
const subResDNSZoneGroups = "privateDnsZoneGroups"

// dnsZoneGroupMaxDepth is the deepest group route: {pe}/privateDnsZoneGroups/{name}.
const dnsZoneGroupMaxDepth = 3

type dnsZoneConfigJSON struct {
	Name       string `json:"name"`
	Properties struct {
		PrivateDNSZoneID string             `json:"privateDnsZoneId"`
		RecordSets       []dnsRecordSetJSON `json:"recordSets"`
	} `json:"properties"`
}

type dnsZoneGroupRequest struct {
	Properties struct {
		PrivateDNSZoneConfigs []dnsZoneConfigJSON `json:"privateDnsZoneConfigs"`
	} `json:"properties"`
}

type dnsZoneGroupResponse struct {
	ID         string                   `json:"id"`
	Name       string                   `json:"name"`
	Type       string                   `json:"type"`
	Etag       string                   `json:"etag,omitempty"`
	Properties dnsZoneGroupResponseProp `json:"properties"`
}

type dnsZoneGroupResponseProp struct {
	ProvisioningState     string              `json:"provisioningState"`
	PrivateDNSZoneConfigs []dnsZoneConfigJSON `json:"privateDnsZoneConfigs"`
}

type dnsZoneGroupListResponse struct {
	Value []dnsZoneGroupResponse `json:"value"`
}

// routeDNSZoneGroup serves PUT/GET/DELETE .../privateEndpoints/{pe}/
// privateDnsZoneGroups/{name} and the group list. PUT goes through the
// handler's PUT writer, so a new group answers 201.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeDNSZoneGroup(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	svc, ok := h.net.(netdriver.AzurePrivateDNSZoneGroups)
	if !ok {
		azurearm.WriteChildNotImplemented(w, &rp)
		return
	}

	if azurearm.TooDeep(w, r, &rp, dnsZoneGroupMaxDepth) {
		return
	}

	ctx := r.Context()

	if rp.SubResourceName == "" {
		h.listDNSZoneGroups(w, r, rp, svc)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putDNSZoneGroup(w, r, rp, svc)
	case http.MethodGet:
		g, err := svc.GetAzurePrivateDNSZoneGroup(ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, dnsZoneGroupResponseFrom(rp, &g))
	case http.MethodDelete:
		writeDeleteResult(w, r, rp, svc.DeleteAzurePrivateDNSZoneGroup(ctx, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName))
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) listDNSZoneGroups(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzurePrivateDNSZoneGroups,
) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	groups, err := svc.ListAzurePrivateDNSZoneGroups(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := dnsZoneGroupListResponse{Value: make([]dnsZoneGroupResponse, 0, len(groups))}
	for i := range groups {
		out.Value = append(out.Value, dnsZoneGroupResponseFrom(rp, &groups[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

//nolint:gocritic // rp is a request-scoped value
func (*Handler) putDNSZoneGroup(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath,
	svc netdriver.AzurePrivateDNSZoneGroups,
) {
	var req dnsZoneGroupRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	group := netdriver.AzurePrivateDNSZoneGroup{Name: rp.SubResourceName}
	for _, c := range req.Properties.PrivateDNSZoneConfigs {
		group.Configs = append(group.Configs, netdriver.AzurePrivateDNSZoneConfig{
			Name: c.Name, PrivateDNSZoneID: c.Properties.PrivateDNSZoneID,
		})
	}

	stored, _, err := svc.PutAzurePrivateDNSZoneGroup(r.Context(), rp.ResourceGroup, rp.ResourceName, group)
	if err != nil {
		writePutChildErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, dnsZoneGroupResponseFrom(rp, &stored))
}

//nolint:gocritic // rp is a request-scoped value
func dnsZoneGroupResponseFrom(rp azurearm.ResourcePath, g *netdriver.AzurePrivateDNSZoneGroup) dnsZoneGroupResponse {
	id := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typePrivateEndpoint, rp.ResourceName) +
		"/" + subResDNSZoneGroups + "/" + g.Name

	configs := make([]dnsZoneConfigJSON, 0, len(g.Configs))

	for _, c := range g.Configs {
		var cfg dnsZoneConfigJSON

		cfg.Name = c.Name
		cfg.Properties.PrivateDNSZoneID = c.PrivateDNSZoneID
		cfg.Properties.RecordSets = recordSetsJSON(c.RecordSets)
		configs = append(configs, cfg)
	}

	return dnsZoneGroupResponse{
		ID:   id,
		Name: g.Name,
		Type: providerName + "/" + typePrivateEndpoint + "/" + subResDNSZoneGroups,
		Etag: etagOf(id),
		Properties: dnsZoneGroupResponseProp{
			ProvisioningState:     provisioningSucceeded,
			PrivateDNSZoneConfigs: configs,
		},
	}
}

// writePutChildErr answers a failed child PUT: a missing parent is ARM's
// ParentResourceNotFound.
func writePutChildErr(w http.ResponseWriter, err error) {
	if cerrors.IsNotFound(err) {
		azurearm.WriteParentNotFound(w, err)
		return
	}

	azurearm.WriteCErr(w, err)
}
