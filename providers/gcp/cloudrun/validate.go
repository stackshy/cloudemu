package cloudrun

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	maxServiceIDLen          = 49
	maxJobIDLen              = 63
	maxServiceDescriptionLen = 512
	maxLabels                = 64
	maxLabelLen              = 63
	maxAnnotationPrefixLen   = 253
	maxAnnotationNameLen     = 63
	fieldLabels              = "labels"
	fieldAnnotations         = "annotations"
	fieldTemplateLabels      = "template.labels"
	fieldTemplateAnnotations = "template.annotations"
)

// resourceIDPattern is the RFC1035 label shape Cloud Run requires of service
// and job ids: lowercase letters, digits and hyphens, starting with a letter
// and not ending with a hyphen.
var resourceIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

// Labels follow Google Cloud's label rules; annotation keys are Kubernetes
// qualified names, an optional DNS prefix and a name.
var (
	labelKeyPattern         = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern       = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
	annotationPrefixPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	annotationNamePattern   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9_.-]{0,61}[a-zA-Z0-9])?$`)
)

// reservedNamespaces lists metadata namespaces Cloud Run API v2 rejects in
// labels and annotations because v1 system metadata moved to first-class fields.
func reservedNamespaces() []string {
	return []string{
		"run.googleapis.com",
		"cloud.googleapis.com",
		"serving.knative.dev",
		"autoscaling.knative.dev",
	}
}

func checkReservedNamespace(field, key string) error {
	prefix, _, hasSlash := strings.Cut(key, "/")
	if !hasSlash {
		return nil
	}

	for _, ns := range reservedNamespaces() {
		if prefix == ns {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: key %q uses reserved namespace %q, which is not supported in Cloud Run API v2.",
				field, key, ns)
		}
	}

	return nil
}

// validateLabels checks the labels a caller sets. An entry unchanged from stored
// passes, so a v2 patch keeps metadata the v1 API wrote.
func validateLabels(field string, labels, stored map[string]string) error {
	if len(labels) > maxLabels {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: at most %d labels are allowed, got %d.", field, maxLabels, len(labels))
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if isUnchanged(labels, stored, k) {
			continue
		}

		if err := checkReservedNamespace(field, k); err != nil {
			return err
		}

		if utf8.RuneCountInString(k) > maxLabelLen || !labelKeyPattern.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: invalid label key %q; must start with a lowercase letter and contain only "+
					"lowercase letters, digits, underscores, and hyphens (max %d characters).",
				field, k, maxLabelLen)
		}

		v := labels[k]
		if utf8.RuneCountInString(v) > maxLabelLen || !labelValuePattern.MatchString(v) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: invalid label value %q for key %q; must contain only lowercase letters, "+
					"digits, underscores, and hyphens (max %d characters).",
				field, v, k, maxLabelLen)
		}
	}

	return nil
}

// validateAnnotations is validateLabels for annotations.
func validateAnnotations(field string, annotations, stored map[string]string) error {
	for _, k := range slices.Sorted(maps.Keys(annotations)) {
		if isUnchanged(annotations, stored, k) {
			continue
		}

		if err := checkReservedNamespace(field, k); err != nil {
			return err
		}

		if !isValidAnnotationKey(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "%s: invalid annotation key %q.", field, k)
		}

		if !utf8.ValidString(annotations[k]) {
			return cerrors.Newf(cerrors.InvalidArgument, "%s: value for annotation %q must be valid UTF-8.", field, k)
		}
	}

	return nil
}

func isUnchanged(m, stored map[string]string, key string) bool {
	old, ok := stored[key]

	return ok && old == m[key]
}

func isValidAnnotationKey(key string) bool {
	prefix, name, hasSlash := strings.Cut(key, "/")
	if !hasSlash {
		return len(key) <= maxAnnotationNameLen && annotationNamePattern.MatchString(key)
	}

	if prefix == "" || len(prefix) > maxAnnotationPrefixLen || !annotationPrefixPattern.MatchString(prefix) {
		return false
	}

	return name != "" && len(name) <= maxAnnotationNameLen && annotationNamePattern.MatchString(name)
}

func validateServiceDescription(desc string) error {
	if n := utf8.RuneCountInString(desc); n > maxServiceDescriptionLen {
		return cerrors.Newf(cerrors.InvalidArgument,
			"description: must be at most %d characters, got %d.", maxServiceDescriptionLen, n)
	}

	return nil
}

// validateServiceMetadata checks the description, labels and annotations of svc
// against stored, the service being updated (empty on create). The v1 API is
// exempt from the v2 label and annotation rules.
func validateServiceMetadata(svc, stored *driver.Service, knative bool) error {
	if err := validateServiceDescription(svc.Description); err != nil {
		return err
	}

	if knative {
		return nil
	}

	if err := validateLabels(fieldLabels, svc.Labels, stored.Labels); err != nil {
		return err
	}

	if err := validateAnnotations(fieldAnnotations, svc.Annotations, stored.Annotations); err != nil {
		return err
	}

	if err := validateLabels(fieldTemplateLabels, svc.TemplateLabels, stored.TemplateLabels); err != nil {
		return err
	}

	return validateAnnotations(fieldTemplateAnnotations, svc.TemplateAnnotations, stored.TemplateAnnotations)
}

// validateJobMetadata is validateServiceMetadata for the labels and annotations
// of a job and of its execution template.
func validateJobMetadata(cfg *driver.JobConfig, stored *driver.Job) error {
	if cfg.KnativeAPI {
		return nil
	}

	if err := validateLabels(fieldLabels, cfg.Labels, stored.Labels); err != nil {
		return err
	}

	if err := validateAnnotations(fieldAnnotations, cfg.Annotations, stored.Annotations); err != nil {
		return err
	}

	execution, was := &cfg.ExecutionTemplate, &stored.ExecutionTemplate
	if err := validateLabels(fieldTemplateLabels, execution.Labels, was.Labels); err != nil {
		return err
	}

	return validateAnnotations(fieldTemplateAnnotations, execution.Annotations, was.Annotations)
}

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
	if err := checkReadable(cfg.Unreadable); err != nil {
		return err
	}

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

	if err := validateBinaryAuthorization(cfg.Settings.BinaryAuthorization); err != nil {
		return err
	}

	if cfg.Settings.StartExecutionToken != "" && cfg.Settings.RunExecutionToken != "" {
		return cerrors.New(cerrors.InvalidArgument,
			"startExecutionToken and runExecutionToken: must set only one of them.")
	}

	if err := validateTaskSettings("template.template", &cfg.Task, cfg.Containers); err != nil {
		return err
	}

	if totalCPUMilli(cfg.Containers) < millisPerCPU {
		return cerrors.New(cerrors.InvalidArgument,
			"template.template.containers.resources.limits.cpu: a job requires at least 1 CPU.")
	}

	return validateRuntime("template.template.containers", cfg.Containers, cfg.ExecutionEnvironment, jobReservedEnv())
}
