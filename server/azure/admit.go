package azure

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// versionAdmitter checks the api-version of a request before its resource
// provider sees it, as ARM does. The route says what the version must look
// like; a path under an ARM root that nothing serves needs one too.
type versionAdmitter struct{ clock config.Clock }

func newVersionAdmitter(clock config.Clock) versionAdmitter { return versionAdmitter{clock: clock} }

// Admit implements server.Admitter.
func (a versionAdmitter) Admit(r *http.Request, c *server.Call) error {
	version := r.URL.Query().Get("api-version")

	switch versionRule(r.URL.Path, c.Route) {
	case server.APIVersionDated:
		return a.checkDated(version, c.Route)
	case server.APIVersionPresent:
		// A caller without a token gets the bearer challenge of the vault first.
		if version == "" && r.Header.Get("Authorization") != "" {
			return cerrors.New(cerrors.InvalidArgument, "api-version must be specified")
		}
	case server.APIVersionUnchecked:
	}

	return nil
}

// versionRule is the rule of route, or of urlPath when no route serves it.
func versionRule(urlPath string, route *server.Route) server.APIVersionRule {
	switch {
	case route != nil:
		return route.APIVersion
	case isARMPath(urlPath):
		return server.APIVersionDated
	}

	return server.APIVersionUnchecked
}

// checkDated refuses a missing api-version, and one that is malformed or outside
// the range of the service.
func (a versionAdmitter) checkDated(version string, route *server.Route) error {
	if version == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingAPIVersion,
			"The api-version query parameter (?api-version=) is required for all requests.")
	}

	service := ""
	if route != nil {
		service = route.Service
	}

	first, last := apiVersionRange(service, a.clock.Now())
	if date, ok := apiVersionDate(version); ok && date >= first && (last == "" || date <= last) {
		return nil
	}

	supported := "The supported versions are dated from '" + first + "'"
	if last != "" {
		supported += " to the current date"
	}

	return cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidAPIVersion,
		"The api-version '"+version+"' is invalid. "+supported+".")
}

// isARMPath reports whether urlPath is under a root of the Resource Manager.
func isARMPath(urlPath string) bool {
	root, _, _ := strings.Cut(strings.TrimLeft(urlPath, "/"), "/")

	return strings.EqualFold(root, "subscriptions") || strings.EqualFold(root, segProviders) || strings.EqualFold(root, "tenants")
}
