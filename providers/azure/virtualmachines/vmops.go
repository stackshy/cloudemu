package virtualmachines

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureVMActions = (*Mock)(nil)

const (
	osLinux      = "Linux"
	osWindows    = "Windows"
	prioritySpot = "Spot"
)

// linuxCommands and windowsCommands are the built-in commands of each OS.
//
//nolint:gochecknoglobals // static lookup table
var linuxCommands = []string{"RunShellScript", "ifconfig"}

//nolint:gochecknoglobals // static lookup table
var windowsCommands = []string{
	"RunPowerShellScript", "ipconfig", "EnableRemotePS", "DisableRemotePS",
	"EnableAdminAccount", "ResetRDPCert", "SetRDPPort", "RDPSettings",
}

// armName is the name a VM has in ARM, or its id.
func armName(inst *instanceData) string {
	if name := inst.Tags[armNameTag]; name != "" {
		return name
	}

	return inst.ID
}

// runningInstance returns the instance, which has to run.
func (m *Mock) runningInstance(instanceID string) (*instanceData, error) {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if inst.State != driver.StateRunning {
		return nil, cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
			"Virtual machine '%s' is not running. This operation requires the VM to be in the running state.", armName(inst))
	}

	return inst, nil
}

// CheckCommand refuses a command the VM cannot run.
func (m *Mock) CheckCommand(_ context.Context, instanceID string, cmd driver.AzureCommand) error {
	inst, err := m.runningInstance(instanceID)
	if err != nil {
		return err
	}

	if cmd.ID == "" {
		return cerrors.New(cerrors.InvalidArgument, "Required parameter 'commandId' is missing (null).")
	}

	system, commands := osLinux, linuxCommands
	if strings.EqualFold(inst.OSType, osWindows) {
		system, commands = osWindows, windowsCommands
	}

	if !slices.ContainsFunc(commands, func(c string) bool { return strings.EqualFold(c, cmd.ID) }) {
		return cerrors.Newf(cerrors.InvalidArgument, "Run command id '%s' is not supported on %s virtual machines. Supported: %s.",
			cmd.ID, system, strings.Join(commands, ", "))
	}

	if strings.HasPrefix(strings.ToLower(cmd.ID), "run") && len(cmd.Script) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "Required parameter 'script' is missing (null).")
	}

	return nil
}

// SimulateEviction deallocates a running Spot VM.
func (m *Mock) SimulateEviction(ctx context.Context, instanceID string) error {
	inst, err := m.runningInstance(instanceID)
	if err != nil {
		return err
	}

	if !strings.EqualFold(inst.Priority, prioritySpot) {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
			"Virtual machine '%s' is not an Azure Spot virtual machine. Simulate eviction is only supported for Spot VMs.", armName(inst))
	}

	return m.Deallocate(ctx, instanceID)
}

// CheckCapture refuses to capture a VM that is not generalized.
func (m *Mock) CheckCapture(_ context.Context, instanceID string) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if !inst.Generalized {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
			"the virtual machine must be generalized before it can be captured")
	}

	return nil
}
