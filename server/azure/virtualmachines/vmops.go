package virtualmachines

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	priorityTagSpot = "Spot"

	// resultSegment is the Location-header endpoint that serves the final
	// result of a long-running POST action (runCommand, assessPatches).
	resultSegment = "operationresults"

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

// runCommandResult is RunCommandResult: one status entry per output stream.
type runCommandResult struct {
	Value []instanceViewStatus `json:"value"`
}

// assessPatchesResult is VirtualMachineAssessPatchesResult.
type assessPatchesResult struct {
	Status                        string `json:"status"`
	AssessmentActivityID          string `json:"assessmentActivityId"`
	RebootPending                 bool   `json:"rebootPending"`
	CriticalAndSecurityPatchCount int    `json:"criticalAndSecurityPatchCount"`
	OtherPatchCount               int    `json:"otherPatchCount"`
	StartDateTime                 string `json:"startDateTime"`
	LastModifiedDateTime          string `json:"lastModifiedDateTime"`
	StartedBy                     string `json:"startedBy"`
	PatchServiceUsed              string `json:"patchServiceUsed"`
	OSType                        string `json:"osType"`
	AvailablePatches              []any  `json:"availablePatches"`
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
		azurearm.WriteError(w, http.StatusConflict, errOperationNotAllowed,
			"Virtual machine '"+rp.ResourceName+"' is not running. This operation requires the VM to be in the running state.")

		return nil, false
	}

	return inst, true
}

func isWindows(inst *computedriver.Instance) bool { return strings.EqualFold(inst.OSType, osWindows) }

// runCommand handles POST virtualMachines/{name}/runCommand. CloudEmu has no
// guest to execute scripts in, so a valid command succeeds with an empty
// stdout/stderr, shaped like the Compute guest-agent reply.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) runCommand(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	var in runCommandInput

	if !azurearm.DecodeJSON(w, r, &in) {
		return
	}

	inst, ok := h.runningVM(w, r, rp)
	if !ok {
		return
	}

	if in.CommandID == "" {
		azurearm.WriteError(w, http.StatusBadRequest, errInvalidParameter, "Required parameter 'commandId' is missing (null).")
		return
	}

	ids := linuxRunCommandIDs
	if isWindows(inst) {
		ids = windowsRunCommandIDs
	}

	if !containsFold(ids, in.CommandID) {
		azurearm.WriteError(w, http.StatusBadRequest, errInvalidParameter,
			"Run command id '"+in.CommandID+"' is not supported on "+osLabel(inst)+" virtual machines. Supported: "+strings.Join(ids, ", ")+".")

		return
	}

	if strings.HasPrefix(strings.ToLower(in.CommandID), "run") && len(in.Script) == 0 {
		azurearm.WriteError(w, http.StatusBadRequest, errInvalidParameter, "Required parameter 'script' is missing (null).")
		return
	}

	writeResultLRO(w, r, rp, inst, runCommandResult{Value: []instanceViewStatus{
		{Code: "ComponentStatus/StdOut/succeeded", Level: statusLevelInfo, DisplayStatus: displayProvisioningSucceeded,
			Message: "Enable succeeded: \n[stdout]\n\n[stderr]\n"},
		{Code: "ComponentStatus/StdErr/succeeded", Level: statusLevelInfo, DisplayStatus: displayProvisioningSucceeded, Message: ""},
	}})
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

// patchAssessor is the Azure-only assessPatches capability of the compute
// provider.
type patchAssessor interface {
	AssessPatches(ctx context.Context, instanceID string) (time.Time, error)
}

// assessPatches handles POST virtualMachines/{name}/assessPatches.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assessPatches(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	assessor, ok := h.compute.(patchAssessor)
	if !ok {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	inst, ok := h.runningVM(w, r, rp)
	if !ok {
		return
	}

	started, err := assessor.AssessPatches(r.Context(), inst.ID)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	now := started.Format(time.RFC3339)
	service := "APT"

	if isWindows(inst) {
		service = "WU"
	}

	writeResultLRO(w, r, rp, inst, assessPatchesResult{
		Status: provisioningSucceeded, AssessmentActivityID: azurearm.ETag(inst.ID, now), StartDateTime: now,
		LastModifiedDateTime: now, StartedBy: "User", PatchServiceUsed: service, OSType: osLabel(inst),
		AvailablePatches: []any{},
	})
}

// reapply handles POST virtualMachines/{name}/reapply: re-provisions the VM
// against its model. The VM keeps its state, so it is an accepted no-op.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) reapply(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if _, err := findByName(r.Context(), h.compute, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeAcceptedAsync(w, r, rp.Subscription, rp.SubResource+"-"+rp.ResourceName)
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
		azurearm.WriteError(w, http.StatusConflict, errOperationNotAllowed,
			"Virtual machine '"+rp.ResourceName+"' is not an Azure Spot virtual machine. Simulate eviction is only supported for Spot VMs.")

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

// writeResultLRO replies 202 to a result-bearing POST action. The Location
// header points at the operationresults endpoint; the result itself rides in
// the URL token (base64url JSON) so the LRO needs no server-side state.
//
//nolint:gocritic // rp is a request-scoped value
func writeResultLRO(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, inst *computedriver.Instance, result any,
) {
	payload, err := json.Marshal(result)
	if err != nil {
		azurearm.WriteError(w, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	base := requestScheme(r) + "://" + r.Host + "/subscriptions/" + rp.Subscription +
		"/providers/" + providerName + "/locations/" + defaultIfEmpty(inst.Region, defaultRegion)

	opID := rp.SubResource + "-" + rp.ResourceName

	w.Header().Set("Azure-AsyncOperation", base+"/operationStatuses/"+opID+"?api-version=2023-09-01")
	w.Header().Set("Location", base+"/"+resultSegment+"/"+base64.RawURLEncoding.EncodeToString(payload)+"?api-version=2023-09-01")
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusAccepted)
}

// serveOperationResult answers GET locations/{l}/operationresults/{token} with
// the result a result-bearing POST action stashed in its Location URL.
func serveOperationResult(w http.ResponseWriter, token string) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || !json.Valid(raw) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "operation result not found"))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
