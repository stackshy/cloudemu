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
	return &driver.APIError{
		Exception:    driver.ExResourceNotFound,
		ResourceID:   id,
		ResourceType: resourceType,
		Err:          errors.Newf(errors.NotFound, "%s %s not found", resourceType, id),
	}
}

// validation builds a ValidationException for an invalid request parameter.
func validation(field, format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExValidation,
		Field:     field,
		Err:       errors.Newf(errors.InvalidArgument, format, args...),
	}
}

// alreadyExists builds the ConflictException for a name that is taken.
func alreadyExists(resourceType, name string) error {
	return &driver.APIError{
		Exception:    driver.ExConflict,
		ResourceID:   name,
		ResourceType: resourceType,
		Err:          errors.Newf(errors.AlreadyExists, "%s %s already exists", resourceType, name),
	}
}

// notActive builds the ConflictException for changing a workspace that is still
// being created, updated or deleted.
func notActive(id, status string) error {
	return &driver.APIError{
		Exception:    driver.ExConflict,
		ResourceID:   id,
		ResourceType: resWorkspace,
		Err:          errors.Newf(errors.FailedPrecondition, "workspace %s is in the %s state", id, status),
	}
}

// quotaExceeded builds the ServiceQuotaExceededException for a full workspace.
func quotaExceeded(workspaceID, resourceType string) error {
	return &driver.APIError{
		Exception:    driver.ExQuotaExceeded,
		ResourceID:   workspaceID,
		ResourceType: resourceType,
		Err: errors.Newf(errors.ResourceExhausted,
			"workspace %s has reached the limit of %d %ss", workspaceID, maxPerWorkspace, resourceType),
	}
}
