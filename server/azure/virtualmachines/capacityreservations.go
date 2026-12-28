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
	resourceTypeCapacityReservationGroups = "capacityReservationGroups"
	subResourceCapacityReservations       = "capacityReservations"
	reservationMaxDepth                   = 3 // {group}/capacityReservations/{name}
)

type reservationGroupRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Zones      []string          `json:"zones"`
	Properties struct {
		SharingProfile *sharingProfileWire `json:"sharingProfile"`
	} `json:"properties"`
}

type sharingProfileWire struct {
	SubscriptionIDs []subResource `json:"subscriptionIds"`
}

type reservationUtilization struct {
	CurrentCapacity          int64         `json:"currentCapacity"`
	VirtualMachinesAllocated []subResource `json:"virtualMachinesAllocated"`
}

type reservationInstanceView struct {
	UtilizationInfo reservationUtilization `json:"utilizationInfo"`
	Statuses        []instanceViewStatus   `json:"statuses"`
}

type reservationInstanceViewWithName struct {
	Name string `json:"name"`
	reservationInstanceView
}

type reservationGroupInstanceView struct {
	CapacityReservations []reservationInstanceViewWithName `json:"capacityReservations"`
}

type reservationGroupRespProps struct {
	CapacityReservations      []subResource                 `json:"capacityReservations"`
	VirtualMachinesAssociated []subResource                 `json:"virtualMachinesAssociated"`
	SharingProfile            *sharingProfileWire           `json:"sharingProfile,omitempty"`
	InstanceView              *reservationGroupInstanceView `json:"instanceView,omitempty"`
}

type reservationGroupResponse struct {
	ID         string                    `json:"id"`
	Name       string                    `json:"name"`
	Type       string                    `json:"type"`
	Location   string                    `json:"location"`
	Tags       map[string]string         `json:"tags,omitempty"`
	Zones      []string                  `json:"zones,omitempty"`
	Properties reservationGroupRespProps `json:"properties"`
}

type reservationSKU struct {
	Name     string `json:"name"`
	Capacity *int64 `json:"capacity,omitempty"`
}

type reservationRequest struct {
	Location string            `json:"location"`
	Tags     map[string]string `json:"tags"`
	Zones    []string          `json:"zones"`
	SKU      *reservationSKU   `json:"sku"`
}

type reservationRespProps struct {
	ReservationID             string                   `json:"reservationId"`
	PlatformFaultDomainCount  int                      `json:"platformFaultDomainCount"`
	ProvisioningState         string                   `json:"provisioningState"`
	ProvisioningTime          string                   `json:"provisioningTime"`
	TimeCreated               string                   `json:"timeCreated"`
	VirtualMachinesAssociated []subResource            `json:"virtualMachinesAssociated"`
	InstanceView              *reservationInstanceView `json:"instanceView,omitempty"`
}

type reservationResponse struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Type       string               `json:"type"`
	Location   string               `json:"location"`
	Tags       map[string]string    `json:"tags,omitempty"`
	Zones      []string             `json:"zones,omitempty"`
	SKU        reservationSKU       `json:"sku"`
	Properties reservationRespProps `json:"properties"`
}

// serveCapacityReservationGroup handles Microsoft.Compute/capacityReservationGroups
// and their capacityReservations.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveCapacityReservationGroup(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	store, ok := h.compute.(computedriver.AzureCapacityReservations)
	if !ok {
		writeNotImplemented(w, resourceTypeCapacityReservationGroups)
		return
	}

	switch {
	case rp.ResourceName == "":
		listReservationGroups(w, r, rp, store)
	case strings.EqualFold(rp.SubResource, subResourceCapacityReservations):
		if !azurearm.TooDeep(w, r, &rp, reservationMaxDepth) {
			serveReservation(w, r, rp, store)
		}
	case !azurearm.GuardLeaf(w, r, &rp):
		serveReservationGroupItem(w, r, rp, store)
	}
}

//nolint:gocritic // rp is a request-scoped value
func listReservationGroups(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureCapacityReservations,
) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	groups, err := store.ListCapacityReservationGroups(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeValueList(w, groups, func(g *computedriver.AzureCapacityReservationGroup) reservationGroupResponse {
		return toReservationGroupResponse(r.Context(), store, g, false)
	})
}

//nolint:gocritic // rp is a request-scoped value
func serveReservationGroupItem(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureCapacityReservations,
) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		putReservationGroup(w, r, rp, store)
	case http.MethodGet:
		g, err := store.GetCapacityReservationGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withView := strings.EqualFold(r.URL.Query().Get(expandParam), expandInstanceView)
		azurearm.WriteJSON(w, http.StatusOK, toReservationGroupResponse(ctx, store, g, withView))
	case http.MethodDelete:
		writeDeleteResult(w, store.DeleteCapacityReservationGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName),
			codeOperationNotAllowed)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putReservationGroup serves PUT (create or replace) and PATCH (tags and
// sharingProfile merged onto the stored group).
//
//nolint:gocritic // rp is a request-scoped value
func putReservationGroup(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureCapacityReservations,
) {
	var req reservationGroupRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	cur, getErr := store.GetCapacityReservationGroup(ctx, rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	var g computedriver.AzureCapacityReservationGroup

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		g = *cur
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	default:
		g = computedriver.AzureCapacityReservationGroup{
			Name: rp.ResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
			Location: req.Location, Zones: req.Zones,
		}
	}

	req.mergeInto(&g, r.Method == http.MethodPut)

	stored, err := store.PutCapacityReservationGroup(ctx, g)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, putStatus(getErr != nil), toReservationGroupResponse(ctx, store, stored, false))
}

// mergeInto copies the fields the request carries onto g. A PUT replaces the
// tags; a PATCH keeps them unless it sends new ones.
func (req *reservationGroupRequest) mergeInto(g *computedriver.AzureCapacityReservationGroup, replace bool) {
	if req.Tags != nil || replace {
		g.Tags = req.Tags
	}

	if req.Zones != nil {
		g.Zones = req.Zones
	}

	if sp := req.Properties.SharingProfile; sp != nil {
		g.SharedSubscriptionIDs = make([]string, 0, len(sp.SubscriptionIDs))
		for _, s := range sp.SubscriptionIDs {
			g.SharedSubscriptionIDs = append(g.SharedSubscriptionIDs, s.ID)
		}
	}
}

func toReservationGroupResponse(
	ctx context.Context, store computedriver.AzureCapacityReservations,
	g *computedriver.AzureCapacityReservationGroup, withView bool,
) reservationGroupResponse {
	reservations, _ := store.ListCapacityReservations(ctx, g.Subscription, g.ResourceGroup, g.Name)

	ids := make([]string, 0, len(reservations))
	for i := range reservations {
		ids = append(ids, reservationID(&reservations[i]))
	}

	props := reservationGroupRespProps{
		CapacityReservations:      subResourceIDs(ids),
		VirtualMachinesAssociated: []subResource{},
	}

	if g.SharedSubscriptionIDs != nil {
		props.SharingProfile = &sharingProfileWire{SubscriptionIDs: subResourceIDs(g.SharedSubscriptionIDs)}
	}

	if withView {
		view := &reservationGroupInstanceView{CapacityReservations: make([]reservationInstanceViewWithName, 0, len(reservations))}
		for i := range reservations {
			view.CapacityReservations = append(view.CapacityReservations,
				reservationInstanceViewWithName{Name: reservations[i].Name, reservationInstanceView: reservationView()})
		}

		props.InstanceView = view
	}

	return reservationGroupResponse{
		ID: azurearm.BuildResourceID(g.Subscription, g.ResourceGroup, providerName,
			resourceTypeCapacityReservationGroups, g.Name),
		Name: g.Name, Type: providerName + "/" + resourceTypeCapacityReservationGroups,
		Location: g.Location, Tags: g.Tags, Zones: g.Zones, Properties: props,
	}
}

func reservationID(res *computedriver.AzureCapacityReservation) string {
	return childID(res.Subscription, res.ResourceGroup, resourceTypeCapacityReservationGroups, res.Group,
		subResourceCapacityReservations, res.Name)
}

// reservationView is the instance view of a reservation no VM uses yet.
func reservationView() reservationInstanceView {
	return reservationInstanceView{
		UtilizationInfo: reservationUtilization{VirtualMachinesAllocated: []subResource{}},
		Statuses:        []instanceViewStatus{succeededStatus()},
	}
}

// serveReservation handles .../capacityReservationGroups/{g}/capacityReservations[/{r}].
//
//nolint:gocritic // rp is a request-scoped value
func serveReservation(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureCapacityReservations,
) {
	ctx := r.Context()
	group, name := rp.ResourceName, rp.SubResourceName

	switch {
	case name == "" && r.Method == http.MethodGet:
		all, err := store.ListCapacityReservations(ctx, rp.Subscription, rp.ResourceGroup, group)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		writeValueList(w, all, func(res *computedriver.AzureCapacityReservation) reservationResponse {
			return toReservationResponse(res, false)
		})
	case name == "":
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	case r.Method == http.MethodPut || r.Method == http.MethodPatch:
		putReservation(w, r, rp, store)
	case r.Method == http.MethodGet:
		res, err := store.GetCapacityReservation(ctx, rp.Subscription, rp.ResourceGroup, group, name)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withView := strings.EqualFold(r.URL.Query().Get(expandParam), expandInstanceView)
		azurearm.WriteJSON(w, http.StatusOK, toReservationResponse(res, withView))
	case r.Method == http.MethodDelete:
		writeAsyncDelete(w, r, store.DeleteCapacityReservation(ctx, rp.Subscription, rp.ResourceGroup, group, name), codeOperationNotAllowed)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putReservation serves PUT (create or replace) and PATCH (sku.capacity and
// tags merged onto the stored reservation).
//
//nolint:gocritic // rp is a request-scoped value
func putReservation(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureCapacityReservations,
) {
	var req reservationRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	group, name := rp.ResourceName, rp.SubResourceName
	cur, getErr := store.GetCapacityReservation(ctx, rp.Subscription, rp.ResourceGroup, group, name)

	var res computedriver.AzureCapacityReservation

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		res = *cur
	case req.Location == "":
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired, msgLocationRequired))
		return
	case req.SKU == nil || req.SKU.Capacity == nil:
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument,
			"Required parameter 'sku' is missing a value: sku.name and sku.capacity are required."))

		return
	default:
		res = computedriver.AzureCapacityReservation{
			Name: name, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Group: group,
			Location: req.Location, Zones: req.Zones,
		}
	}

	req.mergeInto(&res, r.Method == http.MethodPut)

	stored, err := store.PutCapacityReservation(ctx, res)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeAsyncPut(w, r, putStatus(getErr != nil), toReservationResponse(stored, false))
}

func (req *reservationRequest) mergeInto(res *computedriver.AzureCapacityReservation, replace bool) {
	if req.Tags != nil || replace {
		res.Tags = req.Tags
	}

	if req.Zones != nil {
		res.Zones = req.Zones
	}

	if req.SKU == nil {
		return
	}

	if req.SKU.Name != "" {
		res.SKUName = req.SKU.Name
	}

	if req.SKU.Capacity != nil {
		res.Capacity = *req.SKU.Capacity
	}
}

func toReservationResponse(res *computedriver.AzureCapacityReservation, withView bool) reservationResponse {
	capacity := res.Capacity

	props := reservationRespProps{
		ReservationID:             res.ReservationID,
		PlatformFaultDomainCount:  res.PlatformFaultDomainCount,
		ProvisioningState:         provisioningSucceeded,
		ProvisioningTime:          res.ProvisioningTime,
		TimeCreated:               res.TimeCreated,
		VirtualMachinesAssociated: []subResource{},
	}

	if withView {
		view := reservationView()
		props.InstanceView = &view
	}

	return reservationResponse{
		ID:   reservationID(res),
		Name: res.Name, Type: providerName + "/" + resourceTypeCapacityReservationGroups + "/" + subResourceCapacityReservations,
		Location: res.Location, Tags: res.Tags, Zones: res.Zones,
		SKU: reservationSKU{Name: res.SKUName, Capacity: &capacity}, Properties: props,
	}
}
