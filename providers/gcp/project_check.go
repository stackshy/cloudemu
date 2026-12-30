package gcp

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// projectCheck refuses a call whose context names a project that does not exist
// or is pending deletion, so a library user gets the answer a client of the
// server gets. A call that names no project acts in the provider's own one.
type projectCheck struct{ projects scope.Containers }

// Stage puts the check next to the other steps that refuse a call.
func (projectCheck) Stage() config.Stage { return config.StageFault }

// Intercept implements config.Interceptor.
func (c projectCheck) Intercept(ctx context.Context, call *config.Call, next func(context.Context) error) error {
	project := projectID(scope.ProjectOr(ctx, ""))
	// Resource Manager answers for missing and deleted projects itself.
	if !call.CanFail || project == "" || scope.IsAllProjects(ctx) || call.Op.Service == "resourcemanager" {
		return next(ctx)
	}

	if err := driver.CheckProject(ctx, c.projects, project); err != nil {
		return err
	}

	return next(ctx)
}

// projectID returns the project of a name scope. The scope of a regional secret
// is "{project}@{location}", and "organizations:{id}" is in no project.
func projectID(name string) string {
	if strings.HasPrefix(name, "organizations:") {
		return ""
	}

	project, _, _ := strings.Cut(name, "@")

	return project
}
