package driver

// Reasons of the compute requests Azure refuses because of the state of the
// disk or the VM. Each is the ARM error code itself.
// https://learn.microsoft.com/en-us/troubleshoot/azure/virtual-machines/windows/error-messages
const (
	// AzureReasonLocationRequired refuses a resource without a region.
	AzureReasonLocationRequired = "LocationRequired"
	// AzureReasonOperationNotAllowed refuses what the state of a VM, a disk or
	// a group does not allow.
	AzureReasonOperationNotAllowed = "OperationNotAllowed"
	// AzureReasonPropertyChangeNotAllowed refuses to change a value that is
	// fixed at create.
	AzureReasonPropertyChangeNotAllowed = "PropertyChangeNotAllowed"
	// AzureReasonNotFound refuses a reference to a set that does not exist.
	AzureReasonNotFound = "NotFound"
	// AzureReasonConflictingUserInput refuses to attach a disk another VM owns.
	AzureReasonConflictingUserInput = "ConflictingUserInput"
	// AzureReasonResizeWhileActiveSAS refuses to resize a disk with an active SAS.
	AzureReasonResizeWhileActiveSAS = "ChangeDiskSizeWhileActiveSasNotAllowed"
	// AzureReasonInvalidResizeForLargeDisks refuses to grow an attached disk past 4 TiB.
	AzureReasonInvalidResizeForLargeDisks = "InvalidResizeForLargeDisks"
)
