package resourcemanager

import (
	"net/http"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	minProjectIDLen = 6
	maxProjectIDLen = 30
	minNameLen      = 4
	maxNameLen      = 30
	maxLabels       = 64

	reasonCondition = "conditionNotMet"
)

var projectIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`)

func invalid(format string, a ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, a...)
}

func validateID(id string) error {
	if len(id) < minProjectIDLen || len(id) > maxProjectIDLen || !projectIDRe.MatchString(id) {
		return invalid("project_id %q is invalid: must be 6 to 30 lowercase letters, digits or hyphens, "+
			"start with a letter and not end with a hyphen", id)
	}

	return nil
}

func validateParent(p *driver.ResourceID) error {
	if p == nil {
		return nil
	}

	if (p.Type != "organization" && p.Type != "folder") || p.ID == "" {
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

func validateName(n string) error {
	if n != "" && (len(n) < minNameLen || len(n) > maxNameLen) {
		return invalid("name must be between %d and %d characters", minNameLen, maxNameLen)
	}

	return nil
}

// writeCErr writes a driver error. A project in the wrong lifecycle state is
// HTTP 400 here, not the 409 of the shared mapping.
//
// A missing project answers as one the caller may not see.
// https://cloud.google.com/iam/docs/permission-error-messages
func writeCErr(w http.ResponseWriter, err error) {
	if cerrors.ReasonOf(err) == driver.ReasonProjectNotFound {
		err = cerrors.New(cerrors.PermissionDenied, "The caller does not have permission")
	}

	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteCErr(w, wire.WithReason(err, gcprest.ReasonStateNotMet))
		return
	}

	gcprest.WriteCErr(w, err)
}
