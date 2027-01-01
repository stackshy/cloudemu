package azure

import "strings"

// isGenericResourceListing reports the generic resources listing at
// subscription or resource-group scope (/subscriptions/{s}/resources,
// /subscriptions/{s}/resourceGroups/{rg}/resources). ARM lists each resource
// without its properties, so the overlay must not add the request properties
// it captured for the listed ids.
func isGenericResourceListing(urlPath string) bool {
	p := strings.Split(strings.Trim(urlPath, "/"), "/")

	const (
		subListing = 3
		rgListing  = 5
	)

	switch len(p) {
	case subListing:
		return strings.EqualFold(p[2], "resources")
	case rgListing:
		return strings.EqualFold(p[2], "resourcegroups") && strings.EqualFold(p[4], "resources")
	}

	return false
}
