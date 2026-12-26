package azure

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// versionAdmitter rejects a Resource Manager request (resource groups,
// deployments, tags, generic resources, providers, management locks) that
// carries no api-version, or one that is malformed or dated outside the range
// the API has shipped, the way ARM does: before it looks at the resource
// provider. Other resource types keep their own handling, and operation poll
// URLs are exempt.
type versionAdmitter struct{ clock config.Clock }

func newVersionAdmitter(clock config.Clock) versionAdmitter { return versionAdmitter{clock: clock} }

// Admit implements server.Admitter.
func (a versionAdmitter) Admit(r *http.Request, _ *server.Call) error {
	if !isResourceManagerPath(r.URL.Path) {
		return nil
	}

	version := r.URL.Query().Get("api-version")
	if version == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingAPIVersion,
			"The api-version query parameter (?api-version=) is required for all requests.")
	}

	if !validAPIVersion(version, a.clock.Now()) {
		return cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidAPIVersion,
			"The api-version '"+version+"' is invalid. The supported versions are dated from '2014-04-01' to the current date.")
	}

	return nil
}
