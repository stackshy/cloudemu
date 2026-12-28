package driver

// Reasons of the compute requests Azure refuses because of the state of the
// disk or the VM. Each is the ARM error code itself.
// https://learn.microsoft.com/en-us/troubleshoot/azure/virtual-machines/windows/error-messages
const (
	// AzureReasonOperationNotAllowed refuses to delete an attached disk or to
	// generalize a running VM.
	AzureReasonOperationNotAllowed = "OperationNotAllowed"
	// AzureReasonConflictingUserInput refuses to attach a disk another VM owns.
	AzureReasonConflictingUserInput = "ConflictingUserInput"
)
