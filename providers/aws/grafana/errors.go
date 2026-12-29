package grafana

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// Resource types reported in the resourceType member of an exception.
const (
	resWorkspace           = "workspace"
	resAPIKey              = "api key"
	resServiceAccount      = "service account"
	resServiceAccountToken = "service account token"
)

// notFound builds a ResourceNotFoundException for a workspace identified by id
// or ARN.
func notFound(id string) error {
	return resourceNotFound(resWorkspace, id)
}

func resourceNotFound(resourceType, id string) error {
	return errors.NewReasonf(errors.NotFound, driver.ExResourceNotFound, "%s %s not found", resourceType, id).
		WithDetails(driver.ErrorDetail{ResourceID: id, ResourceType: resourceType})
}

// validation builds a ValidationException for an invalid request parameter.
func validation(field, format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExValidation, format, args...).
		WithDetails(driver.ErrorDetail{Field: field})
}

// alreadyExists builds the ConflictException for a name that is taken.
func alreadyExists(resourceType, name string) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, "%s %s already exists", resourceType, name).
		WithDetails(driver.ErrorDetail{ResourceID: name, ResourceType: resourceType})
}

// notActive builds the ConflictException for changing a workspace that is still
// being created, updated or deleted.
func notActive(id, status string) error {
	return errors.NewReasonf(errors.FailedPrecondition, driver.ExConflict, "workspace %s is in the %s state", id, status).
		WithDetails(driver.ErrorDetail{ResourceID: id, ResourceType: resWorkspace})
}

// quotaExceeded builds the ServiceQuotaExceededException for a full workspace.
func quotaExceeded(workspaceID, resourceType string) error {
	return errors.NewReasonf(errors.ResourceExhausted, driver.ExQuotaExceeded,
		"workspace %s has reached the limit of %d %ss", workspaceID, maxPerWorkspace, resourceType).
		WithDetails(driver.ErrorDetail{ResourceID: workspaceID, ResourceType: resourceType})
}
