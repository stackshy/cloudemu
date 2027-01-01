package vpc

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const addressTypeInternal = "INTERNAL"

// internalSubnet is the subnetwork reference of an INTERNAL regional address,
// or "" for any other address.
//
//nolint:gocritic // rp is a request-scoped value
func internalSubnet(rp gcprest.ResourcePath, body map[string]any) string {
	addrType, _ := body["addressType"].(string)
	subnetRef, _ := body["subnetwork"].(string)

	if addrType != addressTypeInternal || rp.Scope != gcprest.ScopeRegions {
		return ""
	}

	return subnetRef
}

// subnetRefParts returns the region and name of a subnetwork reference,
// defaulting the region to fallback for a bare name.
func subnetRefParts(ref, fallback string) (region, name string) {
	parts := strings.Split(ref, "/")
	region, name = fallback, parts[len(parts)-1]

	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "regions" {
			region = parts[i+1]
		}
	}

	return region, name
}

// refProject returns the project a resource reference names, or fallback for
// a bare name or a relative reference with no project.
func refProject(ref, fallback string) string {
	if p := scope.FromPath(ref); p != "" {
		return p
	}

	return fallback
}
