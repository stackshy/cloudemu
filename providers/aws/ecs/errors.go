package ecs

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// ECS exception names surfaced on the wire. The AWS JSON 1.1 deserializer keys
// off these (via the "__type" body) to select a typed SDK error, so they must
// match the aws-sdk-go-v2/service/ecs exception shape names exactly.
const (
	excClusterNotFound          = "ClusterNotFoundException"
	excServiceNotFound          = "ServiceNotFoundException"
	excClient                   = "ClientException"
	excInvalidParameter         = "InvalidParameterException"
	excClusterContainsServices  = "ClusterContainsServicesException"
	excClusterContainsTasks     = "ClusterContainsTasksException"
	excClusterContainsInstances = "ClusterContainsContainerInstancesException"
	excServer                   = "ServerException"
	excTaskSetNotFound          = "TaskSetNotFoundException"
	excServiceNotActive         = "ServiceNotActiveException"
	excConflict                 = "ConflictException"

	excServiceDeploymentNotFound = "ServiceDeploymentNotFoundException"
)

// apiErrf builds an error whose reason is the exception that fits the operation: a
// NotFound in a cluster context is ClusterNotFoundException, in a service context
// ServiceNotFoundException.
func apiErrf(code cerrors.Code, exception, format string, args ...any) error {
	return cerrors.NewReasonf(code, exception, format, args...)
}
