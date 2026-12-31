package scheduler

import (
	"cmp"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

const (
	methodPost  = "POST"
	methodPut   = "PUT"
	methodPatch = "PATCH"
)

// validateTargets checks that a job has one target, with a known method and a
// body only where the method allows one.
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

	if err := validateMethods(cfg); err != nil {
		return err
	}

	return validateBodies(cfg)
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

// validateBodies refuses a request body with an HTTP method that forbids one.
// https://cloud.google.com/scheduler/docs/reference/rest/v1/projects.locations.jobs
func validateBodies(cfg *driver.JobConfig) error {
	if t := cfg.HTTPTarget; t != nil && len(t.Body) > 0 && !allowsBody(t.HTTPMethod, true) {
		return gcperr.Invalid("httpTarget.body is only allowed with POST, PUT, or PATCH")
	}

	if t := cfg.AppEngineHTTPTarget; t != nil && len(t.Body) > 0 && !allowsBody(t.HTTPMethod, false) {
		return gcperr.Invalid("appEngineHttpTarget.body is only allowed with POST or PUT")
	}

	return nil
}

func allowsBody(method string, allowPatch bool) bool {
	switch cmp.Or(method, methodPost) {
	case methodPost, methodPut:
		return true
	case methodPatch:
		return allowPatch
	default:
		return false
	}
}

func validMethod(m string) bool {
	return slices.Contains([]string{"", methodPost, "GET", "HEAD", methodPut, "DELETE", methodPatch, "OPTIONS"}, m)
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
