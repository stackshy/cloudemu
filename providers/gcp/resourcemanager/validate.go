package resourcemanager

import (
	"cmp"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	minNameLen = 4
	maxNameLen = 30
	maxLabels  = 64
)

var projectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

func invalid(format string, a ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, a...)
}

// validateCreate checks a new project.
// https://cloud.google.com/resource-manager/reference/rest/v1/projects
func validateCreate(in *driver.CreateProjectInput) error {
	if !projectID.MatchString(in.ID) {
		return invalid("project_id %q is invalid: must be 6 to 30 lowercase letters, digits or hyphens, "+
			"start with a letter and not end with a hyphen", in.ID)
	}

	return cmp.Or(validateName(in.Name), validateParent(in.Parent), validateLabels(in.Labels))
}

func validateUpdate(id string, in *driver.UpdateProjectInput) error {
	if in.ID != "" && in.ID != id {
		return invalid("project_id is immutable")
	}

	if in.Name != nil {
		if err := validateName(*in.Name); err != nil {
			return err
		}
	}

	if in.Labels != nil {
		return validateLabels(*in.Labels)
	}

	return nil
}

func validateName(n string) error {
	if n != "" && (len(n) < minNameLen || len(n) > maxNameLen) {
		return invalid("name must be between %d and %d characters", minNameLen, maxNameLen)
	}

	return nil
}

func validateParent(p *driver.ResourceID) error {
	if p != nil && ((p.Type != "organization" && p.Type != "folder") || p.ID == "") {
		return invalid("invalid parent: type must be organization or folder with an id")
	}

	return nil
}

func validateLabels(l map[string]string) error {
	if len(l) > maxLabels {
		return invalid("a project can have at most %d labels", maxLabels)
	}

	return nil
}

func masked(mask []string, field string) bool {
	return mask == nil || slices.Contains(mask, field)
}
