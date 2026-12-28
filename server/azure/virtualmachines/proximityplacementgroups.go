package virtualmachines

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	resourceTypeProximityPlacementGroups = "proximityPlacementGroups"
	codeResourceNotFound                 = "ResourceNotFound"
	codeOperationNotAllowed              = "OperationNotAllowed"
	statusLevelInfo                      = "Info"
	listValueKey                         = "value"
)

type ppgIntent struct {
	VMSizes []string `json:"vmSizes,omitempty"`
}

type ppgRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Zones      []string          `json:"zones"`
	Properties struct {
		Type   string     `json:"proximityPlacementGroupType"`
		Intent *ppgIntent `json:"intent"`
	} `json:"properties"`
}

// colocationStatus is the read-only InstanceViewStatus Azure reports when a
// GET asks for includeColocationStatus.
type colocationStatus struct {
	Code          string `json:"code"`
	Level         string `json:"level"`
	DisplayStatus string `json:"displayStatus"`
	Message       string `json:"message"`
}

type ppgRespProps struct {
	Type                    string            `json:"proximityPlacementGroupType"`
	ColocationStatus        *colocationStatus `json:"colocationStatus,omitempty"`
	Intent                  *ppgIntent        `json:"intent,omitempty"`
	VirtualMachines         []subResource     `json:"virtualMachines,omitempty"`
	AvailabilitySets        []subResource     `json:"availabilitySets,omitempty"`
	VirtualMachineScaleSets []subResource     `json:"virtualMachineScaleSets,omitempty"`
}

type ppgResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Zones      []string          `json:"zones,omitempty"`
	Properties ppgRespProps      `json:"properties"`
}

// serveProximityPlacementGroup handles Microsoft.Compute/proximityPlacementGroups
// (CreateOrUpdate/Update/Get/List/Delete).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveProximityPlacementGroup(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	store, ok := h.compute.(computedriver.AzureProximityPlacementGroups)
	if !ok {
		writeNotImplemented(w, resourceTypeProximityPlacementGroups)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	if rp.ResourceName == "" {
		h.listProximityPlacementGroups(w, r, rp, store)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.putProximityPlacementGroup(w, r, rp, store)
	case http.MethodPatch:
		h.patchProximityPlacementGroup(w, r, rp, store)
	case http.MethodGet:
		ppg, err := store.GetProximityPlacementGroup(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withStatus := strings.EqualFold(r.URL.Query().Get("includeColocationStatus"), "true")
		azurearm.WriteJSON(w, http.StatusOK, h.toPPGResponse(r.Context(), ppg, withStatus))
	case http.MethodDelete:
		h.deleteProximityPlacementGroup(w, r, rp, store)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listProximityPlacementGroups(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureProximityPlacementGroups,
) {
	if r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	groups, err := store.ListProximityPlacementGroups(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeValueList(w, groups, func(g *computedriver.AzureProximityPlacementGroup) ppgResponse {
		return h.toPPGResponse(r.Context(), g, false)
	})
}

// writeValueList renders items and writes the ARM {"value": [...]} list
// envelope.
func writeValueList[T, R any](w http.ResponseWriter, items []T, render func(*T) R) {
	out := make([]R, 0, len(items))
	for i := range items {
		out = append(out, render(&items[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{listValueKey: out})
}

// putProximityPlacementGroup replaces the group, answering 201 for a create
// and 200 for an update. Tags are replaced, not merged.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putProximityPlacementGroup(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureProximityPlacementGroups,
) {
	var req ppgRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	if req.Location == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired,
			"The location property is required for this definition."))

		return
	}

	_, getErr := store.GetProximityPlacementGroup(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	ppg := computedriver.AzureProximityPlacementGroup{
		Name: rp.ResourceName, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup,
		Location: req.Location, Tags: req.Tags, Zones: req.Zones, Type: req.Properties.Type,
	}
	if req.Properties.Intent != nil {
		ppg.VMSizes = req.Properties.Intent.VMSizes
	}

	stored, err := store.PutProximityPlacementGroup(r.Context(), ppg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if getErr != nil {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, h.toPPGResponse(r.Context(), stored, false))
}

// patchProximityPlacementGroup serves Update, which carries tags only. A
// supplied tags map replaces the stored one.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) patchProximityPlacementGroup(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureProximityPlacementGroups,
) {
	var req ppgRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ppg, err := store.GetProximityPlacementGroup(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if req.Tags != nil {
		ppg.Tags = req.Tags
	}

	stored, err := store.PutProximityPlacementGroup(r.Context(), *ppg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, h.toPPGResponse(r.Context(), stored, false))
}

// deleteProximityPlacementGroup refuses a group that still has members.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteProximityPlacementGroup(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureProximityPlacementGroups,
) {
	id := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName,
		resourceTypeProximityPlacementGroups, rp.ResourceName)

	vms, sets := h.ppgMembers(r.Context(), rp.Subscription, id)
	if len(vms)+len(sets) > 0 {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonOperationNotAllowed,
			"Proximity Placement Group '"+rp.ResourceName+"' cannot be deleted because it is in use by "+
				"virtual machines or availability sets. Remove them from the group first."))

		return
	}

	// The SDK accepts only 200 for this delete, so an absent group is a 200
	// too, which keeps the delete idempotent.
	_ = store.DeleteProximityPlacementGroup(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	w.WriteHeader(http.StatusOK)
}

// toPPGResponse renders a group with the VMs and availability sets placed in
// it. withStatus adds the colocationStatus a GET asks for with
// includeColocationStatus=true.
func (h *Handler) toPPGResponse(
	ctx context.Context, ppg *computedriver.AzureProximityPlacementGroup, withStatus bool,
) ppgResponse {
	id := azurearm.BuildResourceID(ppg.Subscription, ppg.ResourceGroup, providerName,
		resourceTypeProximityPlacementGroups, ppg.Name)
	vms, sets := h.ppgMembers(ctx, ppg.Subscription, id)

	props := ppgRespProps{Type: ppg.Type, VirtualMachines: vms, AvailabilitySets: sets}

	if len(ppg.VMSizes) > 0 {
		props.Intent = &ppgIntent{VMSizes: ppg.VMSizes}
	}

	if withStatus {
		props.ColocationStatus = &colocationStatus{
			Code: "ColocationStatus/Aligned", Level: statusLevelInfo, DisplayStatus: "Aligned",
			Message: "All resources in the proximity placement group are aligned.",
		}
	}

	return ppgResponse{
		ID: id, Name: ppg.Name, Type: providerName + "/" + resourceTypeProximityPlacementGroups,
		Location: ppg.Location, Tags: ppg.Tags, Zones: ppg.Zones, Properties: props,
	}
}

// ppgMembers lists the VMs and availability sets whose proximityPlacementGroup
// reference is id.
func (h *Handler) ppgMembers(ctx context.Context, subscription, id string) (vms, sets []subResource) {
	if insts, err := h.compute.DescribeInstances(ctx, nil, nil); err == nil {
		for i := range insts {
			inst := &insts[i]
			if inst.State != stateTerminated && strings.EqualFold(inst.Tags[ppgTag], id) {
				vms = append(vms, subResource{ID: azurearm.BuildResourceID(
					tagOr(inst.Tags, subTag, ""), inst.ResourceGroup, providerName, resourceType,
					tagOr(inst.Tags, armNameTag, inst.ID))})
			}
		}
	}

	if store, ok := h.compute.(computedriver.AzureAvailabilitySets); ok {
		all, err := store.ListAvailabilitySets(ctx, subscription, "")
		if err != nil {
			return vms, sets
		}

		for i := range all {
			if strings.EqualFold(all[i].ProximityPlacementGroupID, id) {
				sets = append(sets, subResource{ID: azurearm.BuildResourceID(
					all[i].Subscription, all[i].ResourceGroup, providerName, resourceTypeAvailabilitySets, all[i].Name)})
			}
		}
	}

	return vms, sets
}

// checkProximityPlacementGroup validates a proximityPlacementGroup reference
// on a VM or availability set: the group must exist (404) and sit in the
// resource's location (400 InvalidParameter). An empty reference is valid.
func (h *Handler) checkProximityPlacementGroup(ctx context.Context, ref *subResource, location string) *cerrors.Error {
	if ref == nil || ref.ID == "" {
		return nil
	}

	store, ok := h.compute.(computedriver.AzureProximityPlacementGroups)
	if !ok {
		return nil
	}

	pp, ok := azurearm.ParsePath(ref.ID)
	if !ok || pp.ResourceName == "" || !strings.EqualFold(pp.ResourceType, resourceTypeProximityPlacementGroups) {
		return cerrors.New(cerrors.InvalidArgument, "Proximity placement group id '"+ref.ID+"' is malformed.")
	}

	ppg, err := store.GetProximityPlacementGroup(ctx, pp.Subscription, pp.ResourceGroup, pp.ResourceName)
	if err != nil {
		return cerrors.New(cerrors.NotFound, "The Resource 'Microsoft.Compute/proximityPlacementGroups/"+pp.ResourceName+
			"' under resource group '"+pp.ResourceGroup+"' was not found.")
	}

	if location != "" && subdriver.NormalizeLocation(ppg.Location) != subdriver.NormalizeLocation(location) {
		return cerrors.New(cerrors.InvalidArgument, "Proximity placement group '"+ref.ID+"' is in location '"+ppg.Location+
			"', which differs from the resource location '"+location+"'.")
	}

	return nil
}
