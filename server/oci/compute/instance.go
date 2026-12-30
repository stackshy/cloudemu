package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Instance actions OCI accepts on POST /instances/{id}?action=<action>.
const (
	actionStart     = "START"
	actionStop      = "STOP"
	actionSoftStop  = "SOFTSTOP"
	actionReset     = "RESET"
	actionSoftReset = "SOFTRESET"
)

// preemptionTerminate is the only preemption action OCI defines.
const preemptionTerminate = "TERMINATE"

// serveInstance routes the instances collection. OCI puts the lifecycle action
// on the resource itself as POST /instances/{id}?action=…, not under /actions.
func (h *Handler) serveInstance(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.Sub != "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, "unknown sub-collection "+rt.Sub))
		return
	}

	if rt.ID != "" && r.Method == http.MethodPost {
		h.instanceAction(w, r, rt.ID)
		return
	}

	serveCRUD(w, r, rt, crud{
		create: h.launchInstance,
		list:   h.listInstances,
		get:    h.getInstance,
		update: h.updateInstance,
		remove: h.terminateInstance,
	})
}

func (h *Handler) launchInstance(w http.ResponseWriter, r *http.Request) {
	var req launchInstanceRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	source := toSourceDetails(req.SourceDetails)
	imageID := firstNonEmpty(req.ImageID, source.ID)

	inst, err := h.extras.LaunchOCIInstance(r.Context(), computedriver.OCILaunch{
		CompartmentID: req.CompartmentID,
		Config:        launchConfig(&req, imageID, source),
		Details:       launchDetails(&req, imageID, source),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toInstanceResponse(inst))
}

// launchConfig projects OCI's launch body onto the portable launch config.
// An image launch's boot volume size rides an internal tag the provider reads.
func launchConfig(
	req *launchInstanceRequest, imageID string, source computedriver.OCISourceDetails,
) computedriver.InstanceConfig {
	bootSize := ""
	if source.BootVolumeSizeInGBs != 0 && source.SourceType != sourceBootVolume {
		bootSize = strconv.Itoa(source.BootVolumeSizeInGBs)
	}

	cfg := computedriver.InstanceConfig{
		ImageID:      imageID,
		InstanceType: req.Shape,
		Tags: withInternal(req.FreeformTags, tagDisplayName, req.DisplayName,
			computedriver.OCITagBootVolumeSizeInGBs, bootSize),
		SubnetID: launchSubnet(req),
		UserData: req.Metadata["user_data"],
		Priority: "Regular",
	}

	if req.AvailabilityDomain != "" {
		cfg.Zones = []string{req.AvailabilityDomain}
	}

	if req.CreateVnicDetails != nil {
		cfg.SecurityGroups = req.CreateVnicDetails.NsgIDs
	}

	if req.PreemptibleInstanceConfig != nil {
		cfg.Priority = "Spot"
	}

	return cfg
}

// launchSubnet reads the subnet from createVnicDetails, falling back to the
// deprecated top-level subnetId OCI still accepts.
func launchSubnet(req *launchInstanceRequest) string {
	if req.CreateVnicDetails != nil && req.CreateVnicDetails.SubnetID != "" {
		return req.CreateVnicDetails.SubnetID
	}

	return req.SubnetID
}

// launchDetails collects the OCI-only attributes of a launch.
func launchDetails(
	req *launchInstanceRequest, imageID string, source computedriver.OCISourceDetails,
) computedriver.OCIInstanceDetails {
	if source.SourceType == "" {
		source = computedriver.OCISourceDetails{SourceType: sourceTypeImage, ID: imageID}
	}

	d := computedriver.OCIInstanceDetails{
		DisplayName:        req.DisplayName,
		AvailabilityDomain: req.AvailabilityDomain,
		FaultDomain:        req.FaultDomain,
		Metadata:           req.Metadata,
		ExtendedMetadata:   req.ExtendedMetadata,
		ShapeConfig:        toShapeConfig(req.ShapeConfig),
		SourceDetails:      source,
		AgentConfig:        toAgentConfig(req.AgentConfig),
		DedicatedVMHostID:  req.DedicatedVMHostID,
	}

	if req.CreateVnicDetails != nil {
		d.HostnameLabel = req.CreateVnicDetails.HostnameLabel
	}

	if req.PreemptibleInstanceConfig != nil {
		d.IsPreemptible = true
		d.PreserveBootVolume = req.PreemptibleInstanceConfig.PreemptionAction.PreserveBootVolume
	}

	return d
}

func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	q := r.URL.Query()

	infos, err := h.extras.FindOCIInstances(r.Context(), computedriver.OCIInstanceFilter{
		CompartmentID: compartmentID,
		DisplayName:   q.Get("displayName"),
		Filters:       instanceFilters(r),
		SortBy:        strings.ToUpper(q.Get("sortBy")),
		SortOrder:     strings.ToUpper(q.Get("sortOrder")),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]instanceResponse, 0, len(infos))
	for i := range infos {
		out = append(out, h.toInstanceResponse(&infos[i]))
	}

	writePage(w, r, out)
}

// instanceFilters turns ListInstances' query parameters into driver filters.
func instanceFilters(r *http.Request) []computedriver.DescribeFilter {
	var out []computedriver.DescribeFilter

	for param, name := range map[string]string{
		"availabilityDomain": "availability-domain",
		"lifecycleState":     "lifecycle-state",
	} {
		if v := r.URL.Query().Get(param); v != "" {
			value := v
			if param == "lifecycleState" {
				value = portableInstanceState(v)
			}

			out = append(out, computedriver.DescribeFilter{Name: name, Values: []string{value}})
		}
	}

	return out
}

// portableInstanceState is instanceLifecycle's inverse, so a caller filtering
// on OCI's RUNNING reaches the driver's "running".
func portableInstanceState(state string) string {
	for _, portable := range []string{
		"pending", "running", "stopping", "stopped", "shutting-down", "terminated", "restarting",
	} {
		if instanceLifecycle(portable) == strings.ToUpper(state) {
			return portable
		}
	}

	return state
}

func (h *Handler) getInstance(w http.ResponseWriter, r *http.Request, id string) {
	inst, err := h.extras.GetOCIInstance(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toInstanceResponse(inst))
}

func (h *Handler) updateInstance(w http.ResponseWriter, r *http.Request, id string) {
	inst, findErr := h.extras.GetOCIInstance(r.Context(), id)
	if findErr != nil {
		ocirest.WriteDriverError(w, r, findErr)
		return
	}

	var req updateInstanceRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	updated, err := h.extras.UpdateOCIInstance(r.Context(), id, computedriver.OCIInstanceUpdate{
		Shape:            req.Shape,
		Tags:             updatedTags(inst.Tags, &req),
		DisplayName:      req.DisplayName,
		FaultDomain:      req.FaultDomain,
		Metadata:         req.Metadata,
		ExtendedMetadata: req.ExtendedMetadata,
		ShapeConfig:      toShapeConfig(req.ShapeConfig),
		AgentConfig:      toAgentConfig(req.AgentConfig),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toInstanceResponse(updated))
}

// updatedTags overlays an update onto an instance's tags. OCI leaves what a
// request omits untouched, so a rename keeps the freeform tags and a tag
// update keeps the name.
func updatedTags(current map[string]string, req *updateInstanceRequest) map[string]string {
	out := make(map[string]string, len(current)+len(req.FreeformTags))

	for k, v := range current {
		if req.FreeformTags == nil || strings.HasPrefix(k, internalTagPrefix) {
			out[k] = v
		}
	}

	for k, v := range req.FreeformTags {
		if !strings.HasPrefix(k, internalTagPrefix) {
			out[k] = v
		}
	}

	if req.DisplayName != "" {
		out[tagDisplayName] = req.DisplayName
	}

	return out
}

// instanceAction runs OCI's lifecycle action, which real OCI performs
// asynchronously and CloudEmu completes before the response is written.
func (h *Handler) instanceAction(w http.ResponseWriter, r *http.Request, id string) {
	action := strings.ToUpper(r.URL.Query().Get("action"))
	if action == "" {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "action is required"))
		return
	}

	run, ok := h.actionFor(action)
	if !ok {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented,
			"instance action "+action+" is not emulated; use START, STOP, SOFTSTOP, RESET or SOFTRESET"))

		return
	}

	if err := run(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	inst, err := h.extras.GetOCIInstance(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusOK, h.toInstanceResponse(inst))
}

// actionFor maps an OCI instance action onto the driver call that performs it.
func (h *Handler) actionFor(action string) (func(context.Context, string) error, bool) {
	one := func(run func(context.Context, []string) error) (func(context.Context, string) error, bool) {
		return func(ctx context.Context, id string) error { return run(ctx, []string{id}) }, true
	}

	switch action {
	case actionStart:
		return one(h.compute.StartInstances)
	case actionStop:
		return one(h.compute.StopInstances)
	case actionReset:
		return one(h.compute.RebootInstances)
	case actionSoftStop:
		return h.extras.SoftStopInstance, true
	case actionSoftReset:
		return h.extras.SoftResetInstance, true
	default:
		return nil, false
	}
}

func (h *Handler) terminateInstance(w http.ResponseWriter, r *http.Request, id string) {
	preserve := r.URL.Query().Get("preserveBootVolume") == "true"
	ctx := scope.WithCompartment(r.Context(), h.compartmentOf(id))

	if err := h.extras.TerminateInstance(ctx, id, preserve); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

func (h *Handler) toInstanceResponse(inst *computedriver.Instance) instanceResponse {
	d, _ := h.extras.InstanceDetails(inst.ID)

	out := instanceResponse{
		ID:                 inst.ID,
		CompartmentID:      h.compartmentOf(inst.ID),
		AvailabilityDomain: firstNonEmpty(d.AvailabilityDomain, firstZone(inst.Zones)),
		FaultDomain:        d.FaultDomain,
		DisplayName:        firstNonEmpty(d.DisplayName, tagOr(inst.Tags, tagDisplayName, "")),
		Region:             ocidRegion(inst.ID),
		Shape:              inst.InstanceType,
		ShapeConfig:        toShapeConfigWire(d.ShapeConfig),
		ImageID:            inst.ImageID,
		SourceDetails:      toSourceDetailsWire(d.SourceDetails),
		Metadata:           orEmptyMap(d.Metadata),
		ExtendedMetadata:   d.ExtendedMetadata,
		AgentConfig:        toAgentConfigWire(d.AgentConfig),
		DedicatedVMHostID:  d.DedicatedVMHostID,
		LaunchMode:         launchModeParavirtualized,
		LifecycleState:     instanceLifecycle(inst.State),
		TimeCreated:        h.extras.Created(inst.ID),
		FreeformTags:       freeformOf(inst.Tags),
		DefinedTags:        definedTags{},
	}

	if d.IsPreemptible {
		out.PreemptibleInstanceConfig = &preemptibleInstanceConfig{
			PreemptionAction: preemptionAction{
				Type:               preemptionTerminate,
				PreserveBootVolume: d.PreserveBootVolume,
			},
		}
	}

	return out
}

// ocidRegion is the region segment of an OCID, which is the region an
// instance reports.
func ocidRegion(id string) string {
	parts := strings.Split(id, ".")
	if len(parts) < 4 { //nolint:mnd // ocid1.<type>.<realm>.<region>.<unique>
		return ""
	}

	return parts[3]
}

func firstZone(zones []string) string {
	if len(zones) == 0 {
		return ""
	}

	return zones[0]
}

func orEmptyMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}

	return m
}
