package virtualmachines

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	resourceTypeHostGroups = "hostGroups"
	subResourceHosts       = "hosts"
	hostActionRestart      = "restart"
	hostActionRedeploy     = "redeploy"
	hostActionHostSizes    = "hostsizes"
	hostActionMaxDepth     = 4 // {group}/hosts/{host}/{action}
	hostTypeCount          = 4 // a host family has Type1 to Type4
	codeHostGroupNotEmpty  = "OperationNotAllowed"
)

type hostGroupRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Zones      []string          `json:"zones"`
	Properties struct {
		PlatformFaultDomainCount  *int  `json:"platformFaultDomainCount"`
		SupportAutomaticPlacement *bool `json:"supportAutomaticPlacement"`
		AdditionalCapabilities    *struct {
			UltraSSDEnabled *bool `json:"ultraSSDEnabled"`
		} `json:"additionalCapabilities"`
	} `json:"properties"`
}

type hostGroupCapabilities struct {
	UltraSSDEnabled bool `json:"ultraSSDEnabled"`
}

type hostGroupInstanceView struct {
	Hosts []hostInstanceViewWithName `json:"hosts"`
}

type hostGroupRespProps struct {
	PlatformFaultDomainCount  int                    `json:"platformFaultDomainCount"`
	SupportAutomaticPlacement bool                   `json:"supportAutomaticPlacement"`
	AdditionalCapabilities    *hostGroupCapabilities `json:"additionalCapabilities,omitempty"`
	Hosts                     []subResource          `json:"hosts"`
	InstanceView              *hostGroupInstanceView `json:"instanceView,omitempty"`
}

type hostGroupResponse struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Location   string             `json:"location"`
	Tags       map[string]string  `json:"tags,omitempty"`
	Zones      []string           `json:"zones,omitempty"`
	Properties hostGroupRespProps `json:"properties"`
}

type skuName struct {
	Name string `json:"name"`
}

type hostRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	SKU        *skuName          `json:"sku"`
	Properties struct {
		PlatformFaultDomain  *int    `json:"platformFaultDomain"`
		AutoReplaceOnFailure *bool   `json:"autoReplaceOnFailure"`
		LicenseType          *string `json:"licenseType"`
	} `json:"properties"`
}

type allocatableVMs struct {
	AllocatableVMs []any `json:"allocatableVMs"`
}

type hostInstanceView struct {
	AssetID           string               `json:"assetId"`
	AvailableCapacity allocatableVMs       `json:"availableCapacity"`
	Statuses          []instanceViewStatus `json:"statuses"`
}

type hostInstanceViewWithName struct {
	Name string `json:"name"`
	hostInstanceView
}

type hostRespProps struct {
	PlatformFaultDomain  int               `json:"platformFaultDomain"`
	AutoReplaceOnFailure bool              `json:"autoReplaceOnFailure"`
	LicenseType          string            `json:"licenseType"`
	HostID               string            `json:"hostId"`
	VirtualMachines      []subResource     `json:"virtualMachines"`
	ProvisioningState    string            `json:"provisioningState"`
	ProvisioningTime     string            `json:"provisioningTime"`
	TimeCreated          string            `json:"timeCreated"`
	InstanceView         *hostInstanceView `json:"instanceView,omitempty"`
}

type hostResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	SKU        skuName           `json:"sku"`
	Properties hostRespProps     `json:"properties"`
}

// serveHostGroup handles Microsoft.Compute/hostGroups and their hosts.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveHostGroup(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	store, ok := h.compute.(computedriver.AzureDedicatedHosts)
	if !ok {
		writeNotImplemented(w, resourceTypeHostGroups)
		return
	}

	switch {
	case rp.ResourceName == "":
		h.listHostGroups(w, r, rp, store)
	case strings.EqualFold(rp.SubResource, subResourceHosts):
		if !azurearm.TooDeep(w, r, &rp, hostActionMaxDepth) {
			serveHost(w, r, rp, store)
		}
	case !azurearm.GuardLeaf(w, r, &rp):
		h.serveHostGroupItem(w, r, rp, store)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listHostGroups(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts,
) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	groups, err := store.ListDedicatedHostGroups(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeValueList(w, groups, func(g *computedriver.AzureDedicatedHostGroup) hostGroupResponse {
		return h.toHostGroupResponse(r.Context(), store, g, false)
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveHostGroupItem(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts,
) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		h.putHostGroup(w, r, rp, store)
	case http.MethodGet:
		g, err := store.GetDedicatedHostGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withView := strings.EqualFold(r.URL.Query().Get(expandParam), expandInstanceView)
		azurearm.WriteJSON(w, http.StatusOK, h.toHostGroupResponse(ctx, store, g, withView))
	case http.MethodDelete:
		writeDeleteResult(w, store.DeleteDedicatedHostGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName),
			codeHostGroupNotEmpty)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putHostGroup serves PUT (create or replace) and PATCH (merge onto the stored
// group; tags are replaced when supplied).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putHostGroup(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts,
) {
	var req hostGroupRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	cur, getErr := store.GetDedicatedHostGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	var g computedriver.AzureDedicatedHostGroup

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		g = *cur
		req.mergeInto(&g)
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	default:
		g = computedriver.AzureDedicatedHostGroup{
			Name: rp.ResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
			Location: req.Location,
		}
		req.mergeInto(&g)
		g.Tags, g.Zones = req.Tags, req.Zones
	}

	stored, err := store.PutDedicatedHostGroup(ctx, g)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, putStatus(getErr != nil), h.toHostGroupResponse(ctx, store, stored, false))
}

// mergeInto copies the fields the request carries onto g.
func (req *hostGroupRequest) mergeInto(g *computedriver.AzureDedicatedHostGroup) {
	if req.Tags != nil {
		g.Tags = req.Tags
	}

	if req.Zones != nil {
		g.Zones = req.Zones
	}

	p := &req.Properties
	if p.PlatformFaultDomainCount != nil {
		g.PlatformFaultDomainCount = *p.PlatformFaultDomainCount
	}

	if p.SupportAutomaticPlacement != nil {
		g.SupportAutomaticPlacement = *p.SupportAutomaticPlacement
	}

	if p.AdditionalCapabilities != nil && p.AdditionalCapabilities.UltraSSDEnabled != nil {
		g.UltraSSDEnabled = *p.AdditionalCapabilities.UltraSSDEnabled
	}
}

func (*Handler) toHostGroupResponse(
	ctx context.Context, store computedriver.AzureDedicatedHosts, g *computedriver.AzureDedicatedHostGroup, withView bool,
) hostGroupResponse {
	hosts, _ := store.ListDedicatedHosts(ctx, g.Subscription, g.ResourceGroup, g.Name)

	ids := make([]string, 0, len(hosts))
	for i := range hosts {
		ids = append(ids, hostID(&hosts[i]))
	}

	props := hostGroupRespProps{
		PlatformFaultDomainCount:  g.PlatformFaultDomainCount,
		SupportAutomaticPlacement: g.SupportAutomaticPlacement,
		Hosts:                     subResourceIDs(ids),
	}

	if g.UltraSSDEnabled {
		props.AdditionalCapabilities = &hostGroupCapabilities{UltraSSDEnabled: true}
	}

	if withView {
		view := &hostGroupInstanceView{Hosts: make([]hostInstanceViewWithName, 0, len(hosts))}
		for i := range hosts {
			view.Hosts = append(view.Hosts, hostInstanceViewWithName{Name: hosts[i].Name, hostInstanceView: hostView(&hosts[i])})
		}

		props.InstanceView = view
	}

	return hostGroupResponse{
		ID:   azurearm.BuildResourceID(g.Subscription, g.ResourceGroup, providerName, resourceTypeHostGroups, g.Name),
		Name: g.Name, Type: providerName + "/" + resourceTypeHostGroups,
		Location: g.Location, Tags: g.Tags, Zones: g.Zones, Properties: props,
	}
}

func hostID(host *computedriver.AzureDedicatedHost) string {
	return childID(host.Subscription, host.ResourceGroup, resourceTypeHostGroups, host.HostGroup, subResourceHosts, host.Name)
}

func hostView(host *computedriver.AzureDedicatedHost) hostInstanceView {
	return hostInstanceView{
		AssetID:           host.HostID,
		AvailableCapacity: allocatableVMs{AllocatableVMs: []any{}},
		Statuses: []instanceViewStatus{
			succeededStatus(),
			{Code: "HealthState/available", Level: statusLevelInfo, DisplayStatus: "Host available"},
		},
	}
}

// serveHost handles .../hostGroups/{g}/hosts[/{h}[/{action}]].
//
//nolint:gocritic // rp is a request-scoped value
func serveHost(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts,
) {
	ctx := r.Context()

	switch {
	case rp.SubResourceName == "" && r.Method == http.MethodGet:
		hosts, err := store.ListDedicatedHosts(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		writeValueList(w, hosts, func(host *computedriver.AzureDedicatedHost) hostResponse { return toHostResponse(host, false) })
	case rp.SubResourceName == "":
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	case rp.SubResourceAction != "":
		serveHostAction(w, r, rp, store)
	default:
		serveHostItem(w, r, rp, store)
	}
}

//nolint:gocritic // rp is a request-scoped value
func serveHostItem(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		putHost(w, r, rp, store)
	case http.MethodGet:
		host, err := store.GetDedicatedHost(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withView := strings.EqualFold(r.URL.Query().Get(expandParam), expandInstanceView)
		azurearm.WriteJSON(w, http.StatusOK, toHostResponse(host, withView))
	case http.MethodDelete:
		writeAsyncDelete(w, r, store.DeleteDedicatedHost(ctx, rp.Subscription, rp.ResourceGroup,
			rp.ResourceName, rp.SubResourceName), codeOperationNotAllowed)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putHost serves PUT (create or replace) and PATCH (merge onto the stored
// host).
//
//nolint:gocritic // rp is a request-scoped value
func putHost(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts) {
	var req hostRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	cur, getErr := store.GetDedicatedHost(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)

	var host computedriver.AzureDedicatedHost

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		host = *cur
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	default:
		host = computedriver.AzureDedicatedHost{
			Name: rp.SubResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
			HostGroup: rp.ResourceName, Location: req.Location,
		}
	}

	req.mergeInto(&host)

	stored, err := store.PutDedicatedHost(ctx, host)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeAsyncPut(w, r, putStatus(getErr != nil), toHostResponse(stored, false))
}

func (req *hostRequest) mergeInto(host *computedriver.AzureDedicatedHost) {
	if req.Tags != nil {
		host.Tags = req.Tags
	}

	if req.SKU != nil {
		host.SKUName = req.SKU.Name
	}

	p := &req.Properties
	if p.PlatformFaultDomain != nil {
		host.PlatformFaultDomain = *p.PlatformFaultDomain
	}

	if p.AutoReplaceOnFailure != nil {
		host.AutoReplaceOnFailure = p.AutoReplaceOnFailure
	}

	if p.LicenseType != nil {
		host.LicenseType = *p.LicenseType
	}
}

// serveHostAction serves restart (200), redeploy (202 with an async
// operation) and the hostSizes listing on an existing host.
//
//nolint:gocritic // rp is a request-scoped value
func serveHostAction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts) {
	action := strings.ToLower(rp.SubResourceAction)
	wantMethod := http.MethodPost

	if action == hostActionHostSizes {
		wantMethod = http.MethodGet
	}

	if rp.Rest != "" || r.Method != wantMethod ||
		(action != hostActionRestart && action != hostActionRedeploy && action != hostActionHostSizes) {
		azurearm.RejectChild(w, r, &rp)
		return
	}

	host, err := store.GetDedicatedHost(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	switch action {
	case hostActionRestart:
		w.WriteHeader(http.StatusOK)
	case hostActionRedeploy:
		redeployHost(w, r, rp, store, host.Name)
	default:
		azurearm.WriteJSON(w, http.StatusOK, map[string]any{listValueKey: hostSizes(host.SKUName)})
	}
}

// hostRedeployer is the redeploy action of the compute provider.
type hostRedeployer interface {
	RedeployDedicatedHost(ctx context.Context, subscription, resourceGroup, group, name string) error
}

//nolint:gocritic // rp is a request-scoped value
func redeployHost(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureDedicatedHosts, name string) {
	redeployer, ok := store.(hostRedeployer)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if err := redeployer.RedeployDedicatedHost(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, name); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r)
}

// hostSizes lists the host types of the host's family (DSv3-Type1 to
// DSv3-Type4 for a DSv3 host).
func hostSizes(sku string) []string {
	family, _, _ := strings.Cut(sku, "-Type")

	out := make([]string, 0, hostTypeCount)
	for i := 1; i <= hostTypeCount; i++ {
		out = append(out, family+"-Type"+string(rune('0'+i)))
	}

	return out
}

func toHostResponse(host *computedriver.AzureDedicatedHost, withView bool) hostResponse {
	props := hostRespProps{
		PlatformFaultDomain:  host.PlatformFaultDomain,
		AutoReplaceOnFailure: host.AutoReplaceOnFailure == nil || *host.AutoReplaceOnFailure,
		LicenseType:          host.LicenseType,
		HostID:               host.HostID,
		VirtualMachines:      []subResource{},
		ProvisioningState:    provisioningSucceeded,
		ProvisioningTime:     host.ProvisioningTime,
		TimeCreated:          host.TimeCreated,
	}

	if withView {
		view := hostView(host)
		props.InstanceView = &view
	}

	return hostResponse{
		ID: hostID(host), Name: host.Name, Type: providerName + "/" + resourceTypeHostGroups + "/" + subResourceHosts,
		Location: host.Location, Tags: host.Tags, SKU: skuName{Name: host.SKUName}, Properties: props,
	}
}
