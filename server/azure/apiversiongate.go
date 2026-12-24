package azure

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Path segments the Resource Manager surfaces are recognized by.
const (
	segProviders   = "providers"
	segDeployments = "deployments"
	segResources   = "resources"
	segRegister    = "register"
	segUnregister  = "unregister"
)

// reAPIVersion matches an ARM api-version: a date with an optional preview
// style suffix.
var reAPIVersion = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(-(preview|alpha|beta|privatepreview))?$`)

// firstResourcesAPIVersion is the oldest Microsoft.Resources api-version
// (2014-04-01-preview); anything dated before it was never served.
var firstResourcesAPIVersion = time.Date(2014, time.April, 1, 0, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // constant date

// newAPIVersionGate rejects a Resource Manager request (resource groups,
// deployments, tags, generic resources, providers, management locks) that
// carries no api-version, or one that is malformed or dated outside the range
// the API has shipped, the way ARM does: 400 MissingApiVersionParameter or
// 400 InvalidApiVersionParameter before the request reaches the resource
// provider. Other resource types keep their own handling, and operation poll
// URLs are exempt.
func newAPIVersionGate(clock config.Clock) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if !isResourceManagerPath(r.URL.Path) {
			return r, true
		}

		version := r.URL.Query().Get("api-version")
		if version == "" {
			azurearm.WriteError(w, http.StatusBadRequest, "MissingApiVersionParameter",
				"The api-version query parameter (?api-version=) is required for all requests.")

			return r, false
		}

		if !validAPIVersion(version, clock.Now()) {
			azurearm.WriteError(w, http.StatusBadRequest, "InvalidApiVersionParameter",
				"The api-version '"+version+"' is invalid. The supported versions are dated from '2014-04-01' to the current date.")

			return r, false
		}

		return r, true
	}
}

func validAPIVersion(version string, now time.Time) bool {
	m := reAPIVersion.FindStringSubmatch(version)
	if m == nil {
		return false
	}

	date, err := time.Parse(time.DateOnly, m[1])
	if err != nil {
		return false
	}

	return !date.Before(firstResourcesAPIVersion) && !date.After(now)
}

// isResourceManagerPath reports a request served by Microsoft.Resources or
// Microsoft.Authorization/locks: the resource group collection and items, the
// generic resource listings, tagNames, the provider registration API and any
// path under /providers/Microsoft.Resources or
// /providers/Microsoft.Authorization/locks. Poll URLs (operationresults,
// operationStatuses, whatIfOperationResults) are left alone.
func isResourceManagerPath(urlPath string) bool {
	p := strings.Split(strings.Trim(strings.ToLower(urlPath), "/"), "/")
	if len(p) < 3 || p[0] != "subscriptions" {
		return false
	}

	for _, s := range p {
		if strings.HasPrefix(s, "operationresults") || strings.HasPrefix(s, "operationstatuses") ||
			s == "whatifoperationresults" {
			return false
		}
	}

	lower := strings.ToLower(urlPath)
	if strings.Contains(lower, "/providers/microsoft.resources/") || strings.Contains(lower, "/providers/microsoft.authorization/locks") {
		return true
	}

	return isResourcesSurface(p)
}

// isResourcesSurface matches the Microsoft.Resources paths that do not spell
// the namespace: /subscriptions/{s}/{resourcegroups|resources|tagnames|providers|deployments}...
// and /subscriptions/{s}/resourcegroups/{rg}[/resources|/deployments...].
func isResourcesSurface(p []string) bool {
	switch p[2] {
	case segResources, "tagnames", segDeployments:
		return true
	case segProviders:
		// /subscriptions/{s}/providers[/{ns}[/register|unregister|resourceTypes]].
		return len(p) <= 4 || len(p) == 5 && isProviderAction(p[4])
	case "resourcegroups":
		return len(p) <= 4 || p[4] == segResources || p[4] == segDeployments
	}

	return false
}

func isProviderAction(s string) bool {
	return s == segRegister || s == segUnregister || s == "resourcetypes"
}
