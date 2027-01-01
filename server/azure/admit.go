package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	rpdriver "github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

// versionAdmitter checks the api-version of a request before its resource
// provider sees it, as ARM does. The route says what the version must look
// like; a path under an ARM root that nothing serves needs one too. Without a
// catalog every version of the right form passes.
type versionAdmitter struct{ catalog rpdriver.Catalog }

func newVersionAdmitter(catalog rpdriver.Catalog) versionAdmitter {
	return versionAdmitter{catalog: catalog}
}

// Admit implements server.Admitter.
func (a versionAdmitter) Admit(r *http.Request, c *server.Call) error {
	version := r.URL.Query().Get("api-version")

	switch versionRule(r.URL.Path, c.Route) {
	case server.APIVersionDated:
		return a.checkDated(version, r.URL.Path, c.Internal)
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

// checkDated refuses a missing or malformed api-version, one from before the
// first of Azure, and one the resource type of urlPath never had. A sub-request
// carries the version of the request around it, which is one of another type.
func (a versionAdmitter) checkDated(version, urlPath string, internal bool) error {
	if version == "" {
		// Microsoft.Synapse/operations (and armsynapse.OperationsClient.List) omits api-version.
		if ns, typ := typeOfPath(urlPath); strings.EqualFold(ns, "Microsoft.Synapse") && strings.EqualFold(typ, "operations") {
			return nil
		}

		return cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingAPIVersion,
			"The api-version query parameter (?api-version=) is required for all requests.")
	}

	if date, ok := apiVersionDate(version); !ok || date < firstAPIVersion {
		return cerrors.NewReasonf(cerrors.InvalidArgument, azurearm.ReasonInvalidAPIVersion,
			"The api-version '%s' is invalid. The supported versions are dated from '%s'.", version, firstAPIVersion)
	}

	namespace, typ := typeOfPath(urlPath)
	if internal || a.catalog == nil || typ == "" {
		return nil
	}

	return a.catalog.CheckAPIVersion(namespace, typ, version)
}

// isARMPath reports whether urlPath is under a root of the Resource Manager.
func isARMPath(urlPath string) bool {
	root, _, _ := strings.Cut(strings.TrimLeft(urlPath, "/"), "/")

	return strings.EqualFold(root, "subscriptions") || strings.EqualFold(root, segProviders) || strings.EqualFold(root, "tenants")
}
