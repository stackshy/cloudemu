package compute

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpNameTag is the tag key we use to round-trip the GCP instance name
// through the driver, since the driver indexes by its own ID.
const gcpNameTag = computedriver.GCPNameTag

// instanceTarget resolves the instance an update verb addresses together with
// the updater capability, writing the error when either is missing.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) instanceTarget(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
) (*computedriver.Instance, computedriver.GCPInstances, bool) {
	updater, ok := h.compute.(computedriver.GCPInstances)
	if !ok {
		writeNotImplemented(w, "instance "+rp.Action)
		return nil, nil, false
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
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
func (*Handler) finishInstanceOp(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		writeStateErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) stoppedUpdate(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	what string, u *computedriver.GCPInstanceUpdate,
) {
	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	h.finishInstanceOp(w, r, updater.UpdateStoppedInstanceGCP(r.Context(), inst.ID, what, u))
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

	h.stoppedUpdate(w, r, rp, "service account", &computedriver.GCPInstanceUpdate{ServiceAccount: &body})
}

// setMinCPUPlatform handles POST .../instances/{name}/setMinCpuPlatform.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setMinCPUPlatform(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body instanceExtras
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if err := computedriver.ValidateGCPMinCPUPlatform(body.MinCPUPlatform); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	extras := computedriver.GCPInstanceExtrasOf(inst.Tags)
	extras.MinCPUPlatform = body.MinCPUPlatform

	h.finishInstanceOp(w, r, updater.UpdateStoppedInstanceGCP(r.Context(), inst.ID, "minimum CPU platform",
		&computedriver.GCPInstanceUpdate{Set: map[string]string{keyExtras: encodeJSON(extras)}}))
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

	extras := computedriver.GCPInstanceExtrasOf(inst.Tags)
	extras.DisplayDevice = &body

	h.finishInstanceOp(w, r, updater.UpdateStoppedInstanceGCP(r.Context(), inst.ID, "display device",
		&computedriver.GCPInstanceUpdate{Set: map[string]string{keyExtras: encodeJSON(extras)}}))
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

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	err = h.gce.RenameInstanceGCP(r.Context(), inst.ID, body.CurrentName, body.Name)
	if err == nil {
		h.dropPolicy(r.Context(), rp)
	}

	h.finishInstanceOp(w, r, err)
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

	h.finishInstanceOp(w, r, updater.SimulateMaintenanceEventGCP(r.Context(), inst.ID))
}

// setShieldedIntegrityPolicy handles PATCH
// .../instances/{name}/setShieldedInstanceIntegrityPolicy. The emulator keeps no
// integrity baseline, so relearning it changes nothing.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setShieldedIntegrityPolicy(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	h.finishInstanceOp(w, r, updater.UpdateInstanceGCP(r.Context(), inst.ID, &computedriver.GCPInstanceUpdate{}))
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

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	nic := r.URL.Query().Get("networkInterface")
	body.Interface = &nic

	h.finishInstanceOp(w, r, h.gce.UpdateAccessConfigGCP(r.Context(), inst.ID, &body))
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

	inst, updater, ok := h.instanceTarget(w, r, rp)
	if !ok {
		return
	}

	extras := computedriver.GCPNICSettingsOf(inst.Tags)
	if body.AliasIPRanges != nil {
		extras.AliasIPRanges = body.AliasIPRanges
	}

	if body.StackType != "" {
		extras.StackType = body.StackType
	}

	// The provider refuses the change when the interface is no longer the one the
	// settings were read from.
	u := &computedriver.GCPInstanceUpdate{
		Set:       map[string]string{keyNICExtras: encodeJSON(extras)},
		Interface: &computedriver.GCPInterfaceRef{Name: r.URL.Query().Get("networkInterface"), Fingerprint: body.Fingerprint},
	}

	if !movesNIC(&body, inst) {
		h.finishInstanceOp(w, r, updater.UpdateInstanceGCP(r.Context(), inst.ID, u))
		return
	}

	u.NetworkID, u.SubnetworkID, u.PrivateIP = body.Network, body.Subnetwork, body.NetworkIP

	h.finishInstanceOp(w, r, updater.MoveInstanceNICGCP(r.Context(), inst.ID, u))
}

// movesNIC reports whether body names a different network or subnetwork.
func movesNIC(body *networkInterface, inst *computedriver.Instance) bool {
	differs := func(ref, current string) bool { return ref != "" && lastSegment(ref) != lastSegment(current) }

	return differs(body.Network, inst.NetworkID) || differs(body.Subnetwork, inst.SubnetworkID)
}

// instanceUpdateRequest is the instances.update body: a whole instance with the
// fingerprint it was read at.
type instanceUpdateRequest struct {
	instanceRequest
	Fingerprint string `json:"fingerprint,omitempty"`
}

// updateInstance handles PUT .../instances/{name}. The body replaces the
// instance: labels, network tags, metadata, scheduling and the shielded config
// an omitted block resets to its default. It must carry the current
// fingerprint. A change that needs a restart is refused on a running VM unless
// mostDisruptiveAllowedAction=RESTART.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req instanceUpdateRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.finishInstanceOp(w, r, h.gce.ReplaceInstanceGCP(r.Context(), inst.ID, &computedriver.GCPInstanceReplacement{
		GCPInstanceExtras:    req.instanceExtras,
		Name:                 req.Name,
		Fingerprint:          req.Fingerprint,
		MostDisruptiveAction: r.URL.Query().Get("mostDisruptiveAllowedAction"),
		MachineType:          req.MachineType,
		Disks:                req.Disks,
		NetworkInterfaces:    requestedInterfaces(req.NetworkInterfaces),
		Labels:               req.Labels,
		NetworkTags:          req.Tags.Items,
		Metadata:             req.Metadata.Items,
		ServiceAccounts:      req.ServiceAccounts,
		DeletionProtection:   req.DeletionProtection,
		Scheduling:           withoutNullAffinities(req.Scheduling),
		Shielded:             req.ShieldedInstanceConfig,
	}))
}

func requestedInterfaces(nics []networkInterface) []computedriver.GCPNetworkInterface {
	out := make([]computedriver.GCPNetworkInterface, 0, len(nics))

	for i := range nics {
		n := &nics[i]
		out = append(out, computedriver.GCPNetworkInterface{
			Network: n.Network, Subnetwork: n.Subnetwork, NetworkIP: n.NetworkIP, StackType: n.StackType,
			AliasIPRanges: n.AliasIPRanges, AccessConfigs: n.AccessConfigs,
		})
	}

	return out
}

// writeStateErr writes err, mapping a refused state change to a 400: the verb
// is not valid for the instance's current status. A stale fingerprint stays a 412.
func writeStateErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) && cerrors.ReasonOf(err) != gcprest.ReasonConditionNotMet {
		gcprest.WriteCErr(w, wire.WithReason(err, gcprest.ReasonStateNotMet))
		return
	}

	gcprest.WriteCErr(w, err)
}
