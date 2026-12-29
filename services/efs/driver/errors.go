package driver

// Resource kinds, used to select the precise EFS exception at the wire layer.
// EFS has per-resource typed exceptions (MountTargetNotFound, AccessPointNotFound,
// …), unlike single-exception services, so errors carry the kind they concern.
const (
	KindFileSystem  = "FileSystem"
	KindMountTarget = "MountTarget"
	KindAccessPoint = "AccessPoint"
	KindPolicy      = "Policy"
	KindReplication = "Replication"
	// KindAvailabilityZone marks a mount target placed outside a One Zone
	// file system's zone.
	KindAvailabilityZone = "AvailabilityZone"
	// KindFileSystemState marks an operation rejected because the file system
	// is not in the "available" lifecycle state (IncorrectFileSystemLifeCycleState).
	KindFileSystemState = "FileSystemState"
	// KindValidation marks a request rejected as ValidationException (HTTP 400).
	KindValidation = "Validation"
	// KindConflict marks a request rejected as ConflictException (HTTP 409).
	KindConflict = "Conflict"
)

// ErrorDetails names the EFS resource kind an error concerns, so the server
// answers MountTargetNotFound and not FileSystemNotFound. ResourceID is the id of
// the file system a FileSystemAlreadyExists collides with, which a retried
// CreateFileSystem with the same CreationToken needs.
type ErrorDetails struct {
	Kind       string
	ResourceID string
}
