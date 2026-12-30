package driver

import (
	"context"
	"time"
)

// AzureCommand is the command a run command call asks for.
type AzureCommand struct {
	ID     string
	Script []string
}

// AzureVMActions are the ARM actions on a VM. Only the Azure VM mock
// implements them.
type AzureVMActions interface {
	// AssessPatches returns when the assessment started. The VM has to run.
	AssessPatches(ctx context.Context, instanceID string) (time.Time, error)
	// CheckCommand refuses a command the VM cannot run: it has to be running,
	// and its OS has to know the command.
	CheckCommand(ctx context.Context, instanceID string, cmd AzureCommand) error
	RunCommand(ctx context.Context, instanceID string) (*AzureCommandOutput, error)
	Reapply(ctx context.Context, instanceID string) error
	// SimulateEviction deallocates a running Spot VM and refuses any other.
	SimulateEviction(ctx context.Context, instanceID string) error
	// CheckCapture refuses to capture a VM that is not generalized.
	CheckCapture(ctx context.Context, instanceID string) error
}
