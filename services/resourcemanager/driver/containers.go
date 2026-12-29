package driver

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The reasons a call in a project is refused.
const (
	ReasonProjectNotFound        = "ProjectNotFound"
	ReasonProjectPendingDeletion = "ProjectPendingDeletion"
)

// ProjectNotFound is the error of a project id or number nobody created.
func ProjectNotFound(project string) error {
	return cerrors.NewReasonf(cerrors.NotFound, ReasonProjectNotFound, "Project '%s' not found.", project)
}

// CheckProject returns the error of a call in project when projects does not
// have it as ACTIVE.
func CheckProject(ctx context.Context, projects scope.Containers, project string) error {
	st, ok := projects.State(ctx, scope.Scope{Project: project})

	switch {
	case !ok:
		return ProjectNotFound(project)
	case st != scope.StateActive:
		return cerrors.NewReasonf(cerrors.FailedPrecondition, ReasonProjectPendingDeletion, "Project '%s' has been deleted.", project)
	default:
		return nil
	}
}
