package driver

import "context"

// StepCanceler is an OPTIONAL capability, discovered by type assertion:
// CancelSteps with a StepCancellationOption. The option is SEND_INTERRUPT,
// TERMINATE_PROCESS, or empty for the default.
type StepCanceler interface {
	CancelStepsWithOption(ctx context.Context, clusterID string, stepIDs []string, option string) ([]CancelStepsInfo, error)
}
