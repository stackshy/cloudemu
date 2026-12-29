package virtualmachines

import (
	"encoding/json"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	osLinux   = "Linux"
	osWindows = "Windows"
)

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

// OperationResults renders the results of Microsoft.Compute operations.
type OperationResults struct{}

// RenderOperationResult returns the body of the Location URL of a run command
// or a patch assessment. The other operations have none.
func (OperationResults) RenderOperationResult(op *opdriver.Operation) (json.RawMessage, error) {
	if op.Result == nil {
		return nil, nil
	}

	switch op.Type {
	case "runCommand":
		var out computedriver.AzureCommandOutput
		if err := json.Unmarshal(op.Result, &out); err != nil {
			return nil, err
		}

		return json.Marshal(commandResult(&out))
	case "assessPatches":
		var out computedriver.AzurePatchAssessment
		if err := json.Unmarshal(op.Result, &out); err != nil {
			return nil, err
		}

		return json.Marshal(assessmentResult(&out))
	default:
		return nil, cerrors.Newf(cerrors.Internal, "operation %s: type %q has no result", op.Name, op.Type)
	}
}

// commandResult shapes the output like the reply of the Compute guest agent.
func commandResult(out *computedriver.AzureCommandOutput) runCommandResult {
	return runCommandResult{Value: []instanceViewStatus{
		{
			Code: "ComponentStatus/StdOut/succeeded", Level: statusLevelInfo, DisplayStatus: displayProvisioningSucceeded,
			Message: "Enable succeeded: \n[stdout]\n" + out.Stdout + "\n[stderr]\n" + out.Stderr,
		},
		{Code: "ComponentStatus/StdErr/succeeded", Level: statusLevelInfo, DisplayStatus: displayProvisioningSucceeded},
	}}
}

func assessmentResult(out *computedriver.AzurePatchAssessment) assessPatchesResult {
	started := out.Started.Format(time.RFC3339)
	service, osType := "APT", osLinux

	if strings.EqualFold(out.OSType, osWindows) {
		service, osType = "WU", osWindows
	}

	return assessPatchesResult{
		Status: provisioningSucceeded, AssessmentActivityID: azurearm.ETag(out.InstanceID, started), StartDateTime: started,
		LastModifiedDateTime: started, StartedBy: "User", PatchServiceUsed: service, OSType: osType,
		AvailablePatches: []any{},
	}
}
