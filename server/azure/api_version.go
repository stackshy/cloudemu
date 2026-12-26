package azure

import (
	"regexp"
	"strings"
	"time"

	operationssrv "github.com/stackshy/cloudemu/v2/server/azure/operations"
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

// validAPIVersion reports whether version is well formed and dated inside the
// range the Resource Manager API has shipped.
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
// /providers/Microsoft.Authorization/locks. Poll URLs are left alone.
func isResourceManagerPath(urlPath string) bool {
	p := strings.Split(strings.Trim(strings.ToLower(urlPath), "/"), "/")
	if len(p) < 3 || p[0] != "subscriptions" || operationssrv.IsPollPath(urlPath) {
		return false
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
