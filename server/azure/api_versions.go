package azure

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Path segments of the provider registration API.
const (
	segProviders  = "providers"
	segRegister   = "register"
	segUnregister = "unregister"
)

// firstAPIVersion is the date of the oldest api-version of any resource type,
// 2014-01-01 of Microsoft.Sql.
const firstAPIVersion = "2014-01-01"

// reAPIVersion matches an ARM api-version: a date with an optional preview
// style suffix, which older types write in upper case (2014-07-31-Preview).
var reAPIVersion = regexp.MustCompile(`(?i)^(\d{4}-\d{2}-\d{2})(-(preview|alpha|beta|privatepreview))?$`)

// apiVersionDate returns the date of version, which compares as a string, and
// false when version is malformed.
func apiVersionDate(version string) (date string, ok bool) {
	m := reAPIVersion.FindStringSubmatch(version)
	if m == nil {
		return "", false
	}

	_, err := time.Parse(time.DateOnly, m[1])

	return m[1], err == nil
}

// typeOfPath returns the resource type an ARM path addresses: that of an
// extension resource, not of the resource it hangs on. An action counts as a
// nested type, which the catalog looks up as its parent. typ is empty for a move
// of resources, which any version may ask for.
func typeOfPath(urlPath string) (namespace, typ string) {
	if isMovePath(urlPath) {
		return providerResources, ""
	}

	segs := pathSegments(urlPath)
	if len(segs) == 0 {
		return providerResources, ""
	}

	own, segs := cutContainer(segs)
	namespace, types := innermostType(segs)

	switch {
	case namespace == "" && own != "":
		return providerResources, own
	case namespace == "":
		return providerResources, strings.Join(types, "/")
	case len(types) == 0 || len(types) == 1 && isProviderAction(types[0]):
		return providerResources, segProviders
	case strings.EqualFold(segs[1], "Microsoft.Features"):
		// Microsoft.Features/providers/{namespace}/features asks about the
		// namespace; it is no extension of it.
		return segs[1], types[0]
	}

	return namespace, strings.Join(types, "/")
}

// pathSegments splits urlPath into its non-empty segments, so a double slash
// counts as one separator as it does in the router.
func pathSegments(urlPath string) []string {
	return slices.DeleteFunc(strings.Split(strings.Trim(urlPath, "/"), "/"), func(s string) bool { return s == "" })
}

// cutContainer cuts the subscription and the resource group off a path. own is
// the Microsoft.Resources type of the container, or of what the path asks the
// subscription for, "" for a path of the tenant.
func cutContainer(segs []string) (own string, rest []string) {
	if !strings.EqualFold(segs[0], "subscriptions") {
		return "", segs
	}

	own, rest = segs[0], segs[min(pairLen, len(segs)):]

	switch {
	case len(rest) == 0:
		return own, nil
	case strings.EqualFold(rest[0], "resourceGroups"):
		return "resourceGroups", rest[min(pairLen, len(rest)):]
	}

	return own + "/" + rest[0], rest
}

// isMovePath reports whether urlPath moves the resources of a group. Clients of
// other providers have the call too, such as WebSiteManagementClient.Move of App
// Service, and send a version of their own namespace.
func isMovePath(urlPath string) bool {
	const actionLen = 5 // subscriptions/{id}/resourceGroups/{name}/{action}

	segs := pathSegments(urlPath)

	return len(segs) == actionLen && strings.EqualFold(segs[2], "resourceGroups") &&
		(strings.EqualFold(segs[4], "moveResources") || strings.EqualFold(segs[4], "validateMoveResources"))
}

// isProviderAction reports what the providers API of Microsoft.Resources asks
// about a namespace.
func isProviderAction(seg string) bool {
	return strings.EqualFold(seg, segRegister) || strings.EqualFold(seg, segUnregister) || strings.EqualFold(seg, "resourceTypes")
}
