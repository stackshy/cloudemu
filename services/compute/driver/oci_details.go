package driver

import "github.com/stackshy/cloudemu/v2/services/scope"

// OCIComputeDetails are the attributes OCI shows on a resource that its portable
// type has no field for. The server reads them to write an answer.
type OCIComputeDetails interface {
	Scope(id string) scope.Scope
	Created(id string) string
	InstanceDetails(id string) (OCIInstanceDetails, bool)
	VolumeSource(id string) (OCISourceDetails, int)
	VolumeBackupDetails(id string) (backupType string, boot, ok bool)
}
