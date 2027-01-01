package codeartifact

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
)

// notFound builds a ResourceNotFoundException naming the missing resource.
func notFound(resourceType, resourceID, format string, args ...any) error {
	return errors.NewReasonf(errors.NotFound, driver.ExNotFound, format, args...).
		WithDetails(driver.ResourceDetail{ResourceID: resourceID, ResourceType: resourceType})
}

// validation builds a ValidationException for a request field that breaks the
// API's constraints.
func validation(format string, args ...any) error {
	return errors.NewReasonf(errors.InvalidArgument, driver.ExValidation, format, args...).
		WithDetails(driver.ResourceDetail{Reason: driver.ReasonFieldValidationFailed})
}

// conflict builds a ConflictException for a duplicate resource or an unmet
// precondition, naming the resource it concerns.
func conflict(resourceType, resourceID, format string, args ...any) error {
	return errors.NewReasonf(errors.AlreadyExists, driver.ExConflict, format, args...).
		WithDetails(driver.ResourceDetail{ResourceID: resourceID, ResourceType: resourceType})
}

// quotaExceeded builds a ServiceQuotaExceededException for a service limit.
func quotaExceeded(resourceType, resourceID, format string, args ...any) error {
	return errors.NewReasonf(errors.ResourceExhausted, driver.ExServiceQuota, format, args...).
		WithDetails(driver.ResourceDetail{ResourceID: resourceID, ResourceType: resourceType})
}
