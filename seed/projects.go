package seed

import (
	"context"
	"errors"
	"fmt"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

var (
	errNoProjectDriver = errors.New("fixtures declare gcpProjects but Target.Projects is nil")
	errProjectID       = errors.New("gcpProjects: an id is required")
)

func validateProjects(ids []string, d crmdriver.ResourceManager) error {
	if len(ids) > 0 && d == nil {
		return errNoProjectDriver
	}

	if slices.Contains(ids, "") {
		return errProjectID
	}

	return nil
}

func applyProjects(ctx context.Context, ids []string, d crmdriver.ResourceManager, ignoreExisting bool) error {
	for _, id := range ids {
		if _, err := d.CreateProject(ctx, &crmdriver.CreateProjectInput{ID: id}); err != nil &&
			(!ignoreExisting || !cerrors.IsAlreadyExists(err)) {
			return fmt.Errorf("seed gcp project %q: %w", id, err)
		}
	}

	return nil
}
