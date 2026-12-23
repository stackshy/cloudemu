package cloudrun

import (
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	maxServiceIDLen = 49
	maxJobIDLen     = 63
)

// resourceIDPattern is the RFC1035 label shape Cloud Run requires of service
// and job ids: lowercase letters, digits and hyphens, starting with a letter
// and not ending with a hyphen.
var resourceIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

func validateResourceID(kind, field, id string, maxLen int) error {
	if len(id) > maxLen || !resourceIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field '%s': %q. %s name must use only lowercase alphanumeric characters and dashes, "+
				"must begin with a letter, cannot end with a dash, and cannot be longer than %d characters.",
			field, id, kind, maxLen)
	}

	return nil
}

// The service of a Cloud Function is named after it, and function names run to
// 63 characters.
const maxFunctionServiceIDLen = 63

func validateServiceID(id string, annotations map[string]string) error {
	limit := maxServiceIDLen
	if annotations[driver.AnnotationFunctionID] != "" {
		limit = maxFunctionServiceIDLen
	}

	return validateResourceID("Service", "serviceId", id, limit)
}

func validateJobID(id string) error {
	return validateResourceID("Job", "jobId", id, maxJobIDLen)
}

// validateContainers rejects an empty container list and a container without
// an image, as Cloud Run does for a service revision template or job task
// template.
func validateContainers(path string, cs []driver.Container) error {
	if len(cs) == 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: at least one container is required.", path)
	}

	for i := range cs {
		if cs[i].Image == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s[%d].image: Image is required.", path, i)
		}
	}

	return nil
}

// maxTaskCount is Cloud Run's limit on tasks per execution.
const maxTaskCount = 10000

func validateJobConfig(cfg *driver.JobConfig) error {
	if cfg.TaskCount < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "template.taskCount: must not be negative, got %d.", cfg.TaskCount)
	}

	if cfg.TaskCount > maxTaskCount {
		return cerrors.Newf(cerrors.InvalidArgument, "template.taskCount: must be at most %d, got %d.", maxTaskCount, cfg.TaskCount)
	}

	if cfg.Parallelism < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "template.parallelism: must not be negative, got %d.", cfg.Parallelism)
	}

	if cfg.MaxRetries < 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "template.template.maxRetries: must not be negative, got %d.", cfg.MaxRetries)
	}

	if cfg.MaxRetries > maxMaxRetries {
		return cerrors.Newf(cerrors.InvalidArgument, "template.template.maxRetries: must be at most %d, got %d.",
			maxMaxRetries, cfg.MaxRetries)
	}

	if err := validateTimeout("template.template.timeout", cfg.Timeout, maxJobTimeout); err != nil {
		return err
	}

	if err := validateContainers("template.template.containers", cfg.Containers); err != nil {
		return err
	}

	if totalCPUMilli(cfg.Containers) < millisPerCPU {
		return cerrors.New(cerrors.InvalidArgument,
			"template.template.containers.resources.limits.cpu: a job requires at least 1 CPU.")
	}

	return validateRuntime("template.template.containers", cfg.Containers, cfg.ExecutionEnvironment, jobReservedEnv())
}
