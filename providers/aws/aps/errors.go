package aps

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// Service Quotas codes published for APS, by the limit they name.
const (
	quotaWorkspaces      = "L-8873DB23"
	quotaRules           = "L-3D15CDB4"
	quotaRuleInterval    = "L-8DEDEE8E"
	quotaLabelSets       = "L-2C2449DB"
	quotaOutOfOrder      = "L-719BEE64"
	quotaInhibitionRules = "L-46D5E194"
	quotaRouteNodes      = "L-E3E60B3E"
	quotaTemplates       = "L-0F151AA2"
)

// notFound builds a ResourceNotFoundException-tagged error about one resource.
func notFound(kind, id, format string, args ...any) error {
	return &driver.APIError{
		Exception:    driver.ExResourceNotFound,
		Err:          errors.Newf(errors.NotFound, format, args...),
		ResourceID:   id,
		ResourceType: kind,
	}
}

func workspaceNotFound(id string) error {
	return notFound(kindWorkspace, id, "workspace %s not found", id)
}

func namespaceNotFound(workspaceID, name string) error {
	return notFound(kindRuleGroupsNamespace, name, "rule groups namespace %s not found in workspace %s", name, workspaceID)
}

func detectorNotFound(workspaceID, id string) error {
	return notFound(kindAnomalyDetector, id, "anomaly detector %s not found in workspace %s", id, workspaceID)
}

func scraperNotFound(id string) error {
	return notFound(kindScraper, id, "scraper %s not found", id)
}

// validation builds a ValidationException-tagged error about one input field.
// field is empty when no single field is to blame.
func validation(field, format string, args ...any) error {
	return &driver.APIError{
		Exception: driver.ExValidation,
		Err:       errors.Newf(errors.InvalidArgument, format, args...),
		Field:     field,
	}
}

// conflict builds a ConflictException-tagged error for a duplicate create or a
// stale revision.
func conflict(kind, id, format string, args ...any) error {
	return &driver.APIError{
		Exception:    driver.ExConflict,
		Err:          errors.Newf(errors.AlreadyExists, format, args...),
		ResourceID:   id,
		ResourceType: kind,
	}
}

// quotaExceeded builds a ServiceQuotaExceededException-tagged error. code is
// empty for a quota AWS publishes no code for.
func quotaExceeded(kind, id, code, format string, args ...any) error {
	return &driver.APIError{
		Exception:    driver.ExServiceQuotaExceeded,
		Err:          errors.Newf(errors.ResourceExhausted, format, args...),
		ResourceID:   id,
		ResourceType: kind,
		QuotaCode:    code,
	}
}
