package virtualmachines

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const displayProvisioningSucceeded = "Provisioning succeeded"

// runCommandInput is VirtualMachineRunCommandInput.
type runCommandInput struct {
	CommandID string   `json:"commandId"`
	Script    []string `json:"script,omitempty"`
}

// runCommand handles POST virtualMachines/{name}/runCommand.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) runCommand(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	var in runCommandInput

	if !azurearm.DecodeJSON(w, r, &in) {
		return
	}

	actions, ok := h.compute.(computedriver.AzureVMActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err = actions.CheckCommand(r.Context(), inst.ID, computedriver.AzureCommand{ID: in.CommandID, Script: in.Script}); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if _, err = actions.RunCommand(r.Context(), inst.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r)
}

// assessPatches handles POST virtualMachines/{name}/assessPatches.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assessPatches(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	actions, ok := h.compute.(computedriver.AzureVMActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if _, err = actions.AssessPatches(r.Context(), inst.ID); err != nil {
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
	actions, ok := h.compute.(computedriver.AzureVMActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err = actions.Reapply(r.Context(), inst.ID); err != nil {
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
	actions, ok := h.compute.(computedriver.AzureVMActions)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err = actions.SimulateEviction(r.Context(), inst.ID); err != nil {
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
