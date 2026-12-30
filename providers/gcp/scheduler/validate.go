package scheduler

import (
	"cmp"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

const methodPost = "POST"

// validateTargets checks that a new job has one target with a known method.
// https://cloud.google.com/scheduler/docs/reference/rest/v1/projects.locations.jobs#Job
func validateTargets(cfg *driver.JobConfig) error {
	set := 0

	for _, target := range []bool{cfg.HTTPTarget != nil, cfg.PubsubTarget != nil, cfg.AppEngineHTTPTarget != nil} {
		if target {
			set++
		}
	}

	if set != 1 {
		return gcperr.Invalid("exactly one of httpTarget, pubsubTarget, appEngineHttpTarget must be set")
	}

	return validateMethods(cfg)
}

func validateMethods(cfg *driver.JobConfig) error {
	if cfg.HTTPTarget != nil && !validMethod(cfg.HTTPTarget.HTTPMethod) {
		return gcperr.Invalid("invalid httpTarget.httpMethod")
	}

	if cfg.AppEngineHTTPTarget != nil && !validMethod(cfg.AppEngineHTTPTarget.HTTPMethod) {
		return gcperr.Invalid("invalid appEngineHttpTarget.httpMethod")
	}

	return nil
}

func validMethod(m string) bool {
	return slices.Contains([]string{"", methodPost, "GET", "HEAD", "PUT", "DELETE", "PATCH", "OPTIONS"}, m)
}

// defaultMethods sets POST on a target that names no method.
func defaultMethods(j *driver.Job) {
	if t := j.HTTPTarget; t != nil {
		t.HTTPMethod = cmp.Or(t.HTTPMethod, methodPost)
	}

	if t := j.AppEngineHTTPTarget; t != nil {
		t.HTTPMethod = cmp.Or(t.HTTPMethod, methodPost)
	}
}
