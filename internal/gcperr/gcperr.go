// Package gcperr builds the errors the GCP providers share.
package gcperr

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// ReasonInvalidArgument is the reason of a request whose argument is missing
// or wrong.
const ReasonInvalidArgument = "invalidArgument"

// Invalid refuses a request for a missing or wrong argument.
func Invalid(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, ReasonInvalidArgument, msg)
}

// MissingID refuses a create that names no id for a resource of collection. The
// message names the query parameter that carries the id: workflowId for
// workflows, repositoryId for repositories.
// https://google.aip.dev/133
func MissingID(collection string) error {
	return Invalid(singular(collection) + "Id is required")
}

func singular(collection string) string {
	if stem, ok := strings.CutSuffix(collection, "ies"); ok {
		return stem + "y"
	}

	return strings.TrimSuffix(collection, "s")
}
