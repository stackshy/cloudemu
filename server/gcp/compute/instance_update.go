package compute

import (
	"context"
	"net/http"
	"reflect"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// actionRestart is the mostDisruptiveAllowedAction that lets instances.update
// restart a running VM.
const actionRestart = "RESTART"

// nicName is the one network interface the emulator models.
const nicName = "nic0"

// instanceUpdater is the GCE Mock's capability for changes that need a stopped
// instance, and for simulated maintenance events.
type instanceUpdater interface {
	UpdateStoppedInstanceGCP(instanceID, what string, u *gcecompute.InstanceUpdateGCP) error
	SimulateMaintenanceEventGCP(instanceID string) error
}

// instanceTarget resolves the instance an update verb addresses together with
// the updater capability, writing the error when either is missing.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) instanceTarget(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
) (*computedriver.Instance, instanceUpdater, bool) {
	updater, ok := h.compute.(instanceUpdater)
	if !ok {
		writeNotImplemented(w, "instance "+rp.Action)
		return nil, nil, false
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, nil, false
	}

	return inst, updater, true
}

// finishInstanceOp writes the DONE operation of an instance verb, or the error
// err maps to. A refused state change is a 400, as on the real API.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) finishInstanceOp(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, instanceID, opType string, err error,
) {
	if err != nil {
		writeStateErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.instanceOp(r, rp, instanceID, opType))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) instanceOp(r *http.Request, rp gcprest.ResourcePath, instanceID, opType string) gcprest.Operation {
	return h.ops.RecordDoneTarget(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"instances", rp.ResourceName, numericID(instanceID), opType)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) stoppedUpdate(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	what string, u *gcecompute.InstanceUpdateGCP,
) {
	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, updater.UpdateStoppedInstanceGCP(inst.ID, what, u))
}

// setServiceAccount handles POST .../instances/{name}/setServiceAccount. An
// empty email detaches the service account.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setServiceAccount(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body serviceAccount
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	u := &gcecompute.InstanceUpdateGCP{Remove: []string{keyServiceAccts}}
	if body.Email != "" {
		u = &gcecompute.InstanceUpdateGCP{Set: map[string]string{keyServiceAccts: encodeJSON([]serviceAccount{body})}}
	}

	h.stoppedUpdate(w, r, rp, "service account", u)
}

// setMinCPUPlatform handles POST .../instances/{name}/setMinCpuPlatform.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMinCPUPlatform(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body instanceExtras
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if err := gcecompute.ValidateMinCPUPlatform(body.MinCPUPlatform); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	extras := decodeExtras(inst.Tags)
	extras.MinCPUPlatform = body.MinCPUPlatform

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, updater.UpdateStoppedInstanceGCP(inst.ID, "minimum CPU platform",
		&gcecompute.InstanceUpdateGCP{Set: map[string]string{keyExtras: encodeJSON(extras)}}))
}

// updateDisplayDevice handles PATCH .../instances/{name}/updateDisplayDevice.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateDisplayDevice(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body displayDevice
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	extras := decodeExtras(inst.Tags)
	extras.DisplayDevice = &body

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, updater.UpdateStoppedInstanceGCP(inst.ID, "display device",
		&gcecompute.InstanceUpdateGCP{Set: map[string]string{keyExtras: encodeJSON(extras)}}))
}

// setName handles POST .../instances/{name}/setName, renaming a stopped
// instance.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setName(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body struct {
		Name        string `json:"name"`
		CurrentName string `json:"currentName"`
	}

	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if err := gcecompute.ValidateResourceName(body.Name); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if body.CurrentName != rp.ResourceName {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'currentName': '"+body.CurrentName+"'. Must match the instance's current name.")

		return
	}

	if existing, err := findInZone(r.Context(), h.compute, body.Name, rp.ScopeName); err == nil && existing != nil {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"The resource 'projects/"+rp.Project+"/zones/"+rp.ScopeName+"/instances/"+body.Name+"' already exists")

		return
	}

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	err := updater.UpdateStoppedInstanceGCP(inst.ID, "name",
		&gcecompute.InstanceUpdateGCP{Set: map[string]string{gcpNameTag: body.Name}})
	if err == nil {
		h.dropPolicy(rp)
	}

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, err)
}

// simulateMaintenanceEvent handles POST
// .../instances/{name}/simulateMaintenanceEvent.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) simulateMaintenanceEvent(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, updater.SimulateMaintenanceEventGCP(inst.ID))
}

// setShieldedIntegrityPolicy handles PATCH
// .../instances/{name}/setShieldedInstanceIntegrityPolicy. The emulator keeps no
// integrity baseline, so relearning it changes nothing.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setShieldedIntegrityPolicy(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, _, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, nil)
}

// updateAccessConfig handles POST
// .../instances/{name}/updateAccessConfig?networkInterface=nic0, changing the
// public PTR settings of the access config the body names.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateAccessConfig(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body accessConfig
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, ok := h.nicTarget(w, r, rp)
	if !ok {
		return
	}

	configs := decodeAccessConfigs(inst.Tags)
	name := body.Name

	if name == "" {
		name = accessConfigDefaultName
	}

	for i := range configs {
		if configs[i].Name != name {
			continue
		}

		configs[i].SetPublicPtr = body.SetPublicPtr
		configs[i].PublicPtrDomainName = body.PublicPtrDomainName

		h.applyMutation(w, r, rp, inst.ID, rp.Action, map[string]string{keyAccessConfigs: encodeJSON(configs)}, nil, "")

		return
	}

	gcprest.WriteError(w, http.StatusBadRequest, "invalid", "no accessConfig named "+name)
}

// nicTarget resolves the instance of a network interface verb; the emulator
// models one interface, nic0.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) nicTarget(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
) (*computedriver.Instance, bool) {
	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	if nic := r.URL.Query().Get("networkInterface"); nic != nicName {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'networkInterface': '"+nic+"'. No such network interface.")

		return nil, false
	}

	return inst, true
}

// updateNetworkInterface handles PATCH
// .../instances/{name}/updateNetworkInterface?networkInterface=nic0. Moving the
// interface to another network or subnetwork needs a stopped instance; alias
// ranges and the stack type change live.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateNetworkInterface(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body networkInterface
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	inst, ok := h.nicTarget(w, r, rp)
	if !ok {
		return
	}

	current := instanceNICs(inst, hostFromRequest(r), rp.Project, rp.ScopeName)

	switch {
	case body.Fingerprint == "":
		gcprest.WriteCErr(w, requiredField("fingerprint"))
		return
	case len(current) == 0 || !fingerprintMatches(body.Fingerprint, current[0].Fingerprint):
		writeConditionNotMet(w, "network interface fingerprint")
		return
	}

	extras := decodeNICExtras(inst.Tags)
	if body.AliasIPRanges != nil {
		extras.AliasIPRanges = body.AliasIPRanges
	}

	if body.StackType != "" {
		extras.StackType = body.StackType
	}

	set := map[string]string{keyNICExtras: encodeJSON(extras)}

	if !movesNIC(&body, &current[0]) {
		h.applyMutation(w, r, rp, inst.ID, rp.Action, set, nil, "")
		return
	}

	h.moveNIC(w, r, rp, inst, &body, set)
}

// movesNIC reports whether body names a different network or subnetwork.
func movesNIC(body, current *networkInterface) bool {
	differs := func(ref, link string) bool { return ref != "" && lastSegment(ref) != lastSegment(link) }

	return differs(body.Network, current.Network) || differs(body.Subnetwork, current.Subnetwork)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) moveNIC(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, inst *computedriver.Instance,
	body *networkInterface, set map[string]string,
) {
	updater, ok := h.compute.(instanceUpdater)
	if !ok {
		writeNotImplemented(w, "instance updateNetworkInterface")
		return
	}

	network := body.Network
	if network == "" {
		network = tagOr(inst.Tags, keyNetwork, "")
	}

	if err := h.checkNetwork(r.Context(), rp.Project, network); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	subnet := body.Subnetwork
	if subnet == "" {
		subnet = h.autoSubnetFor(r.Context(), network, rp.ScopeName)
	}

	if network != "" {
		set[keyNetwork] = network
	}

	u := &gcecompute.InstanceUpdateGCP{Set: set, SubnetID: subnet}

	if subnet != "" {
		region, name := parseSubnetRef(subnet, rp.ScopeName)
		unlock := ipalloc.LockSubnet(subnetProject(subnet, rp.Project), region, name)

		defer unlock()

		u.PrivateIP = h.privateIPFor(r.Context(), &instanceRequest{NetworkInterfaces: []networkInterface{*body}}, subnet, rp.ScopeName)
	}

	h.finishInstanceOp(w, r, rp, inst.ID, rp.Action, updater.UpdateStoppedInstanceGCP(inst.ID, "network", u))
}

// instanceUpdateRequest is the instances.update body: a whole instance with the
// fingerprint it was read at.
type instanceUpdateRequest struct {
	instanceRequest
	Fingerprint string `json:"fingerprint,omitempty"`
}

// instanceChange is what an instances.update body changes. Restart is set when
// a change only applies to a stopped instance.
type instanceChange struct {
	update  gcecompute.InstanceUpdateGCP
	restart bool
}

// updateInstance handles PUT .../instances/{name}. Labels, network tags and
// metadata are replaced; the other blocks keep their value when omitted. A
// change that needs a restart is refused on a running VM unless
// mostDisruptiveAllowedAction=RESTART.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req instanceUpdateRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	if req.Name != "" && req.Name != rp.ResourceName {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for field 'resource.name': '"+req.Name+"'. Use setName to rename an instance.")

		return
	}

	if current := h.toInstanceResponse(r.Context(), inst, rp.Project, hostFromRequest(r)); !fingerprintMatches(
		req.Fingerprint, current.Fingerprint) {
		writeConditionNotMet(w, "fingerprint")
		return
	}

	change, err := planInstanceUpdate(inst, &req.instanceRequest, rp)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	allowed := strings.ToUpper(r.URL.Query().Get("mostDisruptiveAllowedAction"))
	running := gcpStatusFor(inst.State) != statusTerminated

	if change.restart && running && allowed != actionRestart {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"This update requires a RESTART of the instance. Set mostDisruptiveAllowedAction to RESTART or stop the instance.")

		return
	}

	h.finishInstanceOp(w, r, rp, inst.ID, "update", h.applyInstanceUpdate(r.Context(), updater, inst.ID, change, running))
}

// applyInstanceUpdate writes the change, stopping and starting a running VM
// around a change that needs it.
func (h *Handler) applyInstanceUpdate(
	ctx context.Context, updater instanceUpdater, instanceID string, change *instanceChange, running bool,
) error {
	u := &change.update

	if !change.restart {
		mutator, ok := h.compute.(instanceMutator)
		if !ok {
			return nil
		}

		return mutator.MutateInstanceGCP(instanceID, u.Set, u.Remove, u.MachineType)
	}

	if running {
		if err := h.compute.StopInstances(ctx, []string{instanceID}); err != nil {
			return err
		}
	}

	if err := updater.UpdateStoppedInstanceGCP(instanceID, "settings", u); err != nil {
		return err
	}

	if running {
		return h.compute.StartInstances(ctx, []string{instanceID})
	}

	return nil
}

// planInstanceUpdate validates an update body against the instance and turns it
// into the record changes it asks for.
//
//nolint:gocritic // rp is a request-scoped value
func planInstanceUpdate(
	inst *computedriver.Instance, req *instanceRequest, rp gcprest.ResourcePath,
) (*instanceChange, error) {
	change := &instanceChange{update: gcecompute.InstanceUpdateGCP{Set: map[string]string{}}}

	if err := planMachineAndCPU(change, inst, req, rp); err != nil {
		return nil, err
	}

	if err := planSchedulingAndShielded(change, inst, req); err != nil {
		return nil, err
	}

	planReplacedBlocks(change, inst, req)

	return change, nil
}

//nolint:gocritic // rp is a request-scoped value
func planMachineAndCPU(
	change *instanceChange, inst *computedriver.Instance, req *instanceRequest, rp gcprest.ResourcePath,
) error {
	if t := machineTypeShort(req.MachineType); t != "" && t != inst.InstanceType {
		if err := checkMachineType(t, rp.Project, rp.ScopeName); err != nil {
			return err
		}

		change.update.MachineType = t
		change.restart = true
	}

	if err := gcecompute.ValidateMinCPUPlatform(req.MinCPUPlatform); err != nil {
		return err
	}

	extras := decodeExtras(inst.Tags)
	next := req.instanceExtras
	next.Hostname = extras.Hostname

	if next.MinCPUPlatform == "" {
		next.MinCPUPlatform = extras.MinCPUPlatform
	}

	change.restart = change.restart || next.MinCPUPlatform != extras.MinCPUPlatform
	change.update.Set[keyExtras] = encodeJSON(next)

	return nil
}

func planSchedulingAndShielded(change *instanceChange, inst *computedriver.Instance, req *instanceRequest) error {
	if req.Scheduling != nil {
		current := decodeScheduling(inst.Tags)

		sched, err := normalizeScheduling(req.Scheduling)
		if err != nil {
			return err
		}

		change.restart = change.restart || changesPreemption(current, sched)
		change.update.Set[keyScheduling] = encodeJSON(sched)
	}

	if req.ShieldedInstanceConfig != nil {
		current := decodeShieldedConfig(inst.Tags)
		merged := normalizeShielded(current, req.ShieldedInstanceConfig)

		change.restart = change.restart || !reflect.DeepEqual(current, merged)
		change.update.Set[keyShielded] = encodeJSON(merged)
	}

	return nil
}

// planReplacedBlocks applies the blocks an update replaces or clears.
func planReplacedBlocks(change *instanceChange, inst *computedriver.Instance, req *instanceRequest) {
	u := &change.update

	for k := range userLabels(inst.Tags) {
		if _, keep := req.Labels[k]; !keep {
			u.Remove = append(u.Remove, k)
		}
	}

	for k, v := range req.Labels {
		u.Set[k] = v
	}

	u.Set[keyNetTags] = encodeJSON(req.Tags.Items)
	u.Set[keyMetadata] = encodeJSON(req.Metadata.Items)

	if req.DeletionProtection {
		u.Set[keyDeletionProtection] = tagValueTrue
	} else {
		u.Remove = append(u.Remove, keyDeletionProtection)
	}

	if req.ServiceAccounts == nil {
		return
	}

	accounts := encodeJSON(req.ServiceAccounts)
	change.restart = change.restart || accounts != encodeJSON(decodeServiceAccounts(inst.Tags))
	u.Set[keyServiceAccts] = accounts
}

// writeStateErr writes err, mapping a refused state change to a 400: the verb
// is not valid for the instance's current status.
func writeStateErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "conditionNotMet", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}
