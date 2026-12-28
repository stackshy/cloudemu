package virtualmachines

import (
	"context"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	priorityTagSpot = "Spot"

	errOperationNotAllowed = "OperationNotAllowed"

	displayProvisioningSucceeded = "Provisioning succeeded"
)

// linuxRunCommandIDs / windowsRunCommandIDs are the built-in command ids
// Compute accepts per guest OS.
//
//nolint:gochecknoglobals // static lookup table
var linuxRunCommandIDs = []string{"RunShellScript", "ifconfig"}

//nolint:gochecknoglobals // static lookup table
var windowsRunCommandIDs = []string{
	"RunPowerShellScript", "ipconfig", "EnableRemotePS", "DisableRemotePS",
	"EnableAdminAccount", "ResetRDPCert", "SetRDPPort", "RDPSettings",
}

// runCommandInput is VirtualMachineRunCommandInput.
type runCommandInput struct {
	CommandID string   `json:"commandId"`
	Script    []string `json:"script,omitempty"`
}

// runningVM resolves the VM and requires it to be running, as the guest-agent
// backed actions (runCommand, assessPatches) do on real Azure.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) runningVM(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) (*computedriver.Instance, bool) {
	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return nil, false
	}

	if inst.State != stateRunning {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonOperationNotAllowed,
			"Virtual machine '"+rp.ResourceName+"' is not running. This operation requires the VM to be in the running state."))

		return nil, false
	}

	return inst, true
}

func isWindows(inst *computedriver.Instance) bool { return strings.EqualFold(inst.OSType, osWindows) }

// runCommand handles POST virtualMachines/{name}/runCommand.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) runCommand(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	var in runCommandInput

	if !azurearm.DecodeJSON(w, r, &in) {
		return
	}

	actions, ok := h.compute.(vmActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, ok := h.runningVM(w, r, rp)
	if !ok {
		return
	}

	if in.CommandID == "" {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Required parameter 'commandId' is missing (null)."))
		return
	}

	ids := linuxRunCommandIDs
	if isWindows(inst) {
		ids = windowsRunCommandIDs
	}

	if !containsFold(ids, in.CommandID) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument,
			"Run command id '"+in.CommandID+"' is not supported on "+osLabel(inst)+" virtual machines. Supported: "+strings.Join(ids, ", ")+"."))

		return
	}

	if strings.HasPrefix(strings.ToLower(in.CommandID), "run") && len(in.Script) == 0 {
		azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Required parameter 'script' is missing (null)."))
		return
	}

	if _, err := actions.RunCommand(r.Context(), inst.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r)
}

func osLabel(inst *computedriver.Instance) string {
	if isWindows(inst) {
		return osWindows
	}

	return osLinux
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}

	return false
}

// vmActions are the Azure-only actions of the compute provider on a VM.
type vmActions interface {
	AssessPatches(ctx context.Context, instanceID string) (time.Time, error)
	RunCommand(ctx context.Context, instanceID string) (*computedriver.AzureCommandOutput, error)
	Reapply(ctx context.Context, instanceID string) error
}

// assessPatches handles POST virtualMachines/{name}/assessPatches.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assessPatches(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	actions, ok := h.compute.(vmActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, ok := h.runningVM(w, r, rp)
	if !ok {
		return
	}

	if _, err := actions.AssessPatches(r.Context(), inst.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r)
}

// reapply handles POST virtualMachines/{name}/reapply: re-provisions the VM
// against its model.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) reapply(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	actions, ok := h.compute.(vmActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := actions.Reapply(r.Context(), inst.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r)
}

// simulateEviction handles POST virtualMachines/{name}/simulateEviction. Only a
// running Spot VM can be evicted; it is deallocated (the default eviction
// policy) and the call answers 204.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) simulateEviction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	inst, ok := h.runningVM(w, r, rp)
	if !ok {
		return
	}

	if !strings.EqualFold(inst.Priority, priorityTagSpot) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonOperationNotAllowed,
			"Virtual machine '"+rp.ResourceName+"' is not an Azure Spot virtual machine. Simulate eviction is only supported for Spot VMs."))

		return
	}

	var err error
	if ctrl, ok := h.compute.(computedriver.AzureVMController); ok {
		err = ctrl.Deallocate(r.Context(), inst.ID)
	} else {
		err = h.compute.StopInstances(r.Context(), []string{inst.ID})
	}

	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// vmSizes handles GET virtualMachines/{name}/vmSizes: the sizes the VM can be
// resized to (the full catalog here).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) vmSizes(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if _, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, vmSizeList())
}
