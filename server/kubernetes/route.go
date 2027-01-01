package kubernetes

import (
	"strings"
)

// namespacesSegment is the URL segment that introduces a namespaced
// resource in Kubernetes REST paths, e.g. /api/v1/namespaces/{ns}/pods.
const namespacesSegment = "namespaces"

// pathSegAPI and pathSegAPIs are the leading URL segments that distinguish
// core (/api/v1) from grouped (/apis/{group}/{version}) resource paths.
const (
	pathSegAPI  = "api"
	pathSegAPIs = "apis"
)

// resourceRoute holds the pieces every Kubernetes REST URL decomposes into.
type resourceRoute struct {
	APIGroup    string // "" for core (/api/v1), "apps" for /apis/apps/v1, etc.
	APIVersion  string // e.g. "v1"
	Namespace   string // "" for cluster-scoped resources
	Resource    string // "namespaces", "configmaps", "pods", …
	Name        string // "" for collection requests (LIST / CREATE)
	Subresource string // "" for the object itself, else "status", "scale", …
}

// parseRoute splits a Kubernetes REST path into its semantic pieces. The
// path is what follows the /k8s/<uid> prefix. Returns nil for a non-resource
// path such as /api, /apis/apps/v1 or /version.
//
// Supported shapes:
//
//	/api/v1/{resource}                          cluster-scoped collection
//	/api/v1/{resource}/{name}                   cluster-scoped item
//	/api/v1/namespaces/{ns}/{resource}          namespaced collection
//	/api/v1/namespaces/{ns}/{resource}/{name}   namespaced item
//	/apis/{group}/{version}/...                 same shapes under a group
func parseRoute(path string) *resourceRoute {
	parts := splitPath(path)

	switch {
	case len(parts) >= 2 && parts[0] == pathSegAPI:
		return parseCoreRoute(parts[1:])
	case len(parts) >= 3 && parts[0] == pathSegAPIs:
		return parseGroupRoute(parts[1:])
	default:
		return nil
	}
}

// parseCoreRoute handles /api/v1/... after "api" has been stripped.
//
// parts[0] is the version and the rest is the resource path.
func parseCoreRoute(parts []string) *resourceRoute {
	if len(parts) < pathSegsCoreCollection {
		return nil
	}

	r := &resourceRoute{APIGroup: "", APIVersion: parts[0]}

	return fillResourceRoute(r, parts[1:])
}

// parseGroupRoute handles /apis/{group}/{version}/... after "apis" has been
// stripped.
func parseGroupRoute(parts []string) *resourceRoute {
	if len(parts) < pathSegsGroupCollection {
		return nil
	}

	r := &resourceRoute{APIGroup: parts[0], APIVersion: parts[1]}

	return fillResourceRoute(r, parts[2:])
}

// fillResourceRoute fills in the Namespace/Resource/Name/Subresource fields
// from the path tail. It supports both cluster-scoped and namespaced shapes,
// each with an optional trailing subresource segment (e.g. .../{name}/scale or
// .../{name}/status).
func fillResourceRoute(r *resourceRoute, tail []string) *resourceRoute {
	switch len(tail) {
	case pathSegsResourceOnly:
		r.Resource = tail[0]

		return r
	case pathSegsResourceAndName:
		r.Resource = tail[0]
		r.Name = tail[1]

		return r
	case pathSegsNamespacedCollection:
		// Ambiguous length: either "namespaces/{ns}/{resource}" (namespaced
		// collection) or "{resource}/{name}/{subresource}" (cluster-scoped
		// item subresource). The "namespaces" marker disambiguates.
		if tail[0] == namespacesSegment {
			r.Namespace = tail[1]
			r.Resource = tail[2]

			return r
		}

		r.Resource = tail[0]
		r.Name = tail[1]
		r.Subresource = tail[2]

		return r
	case pathSegsNamespacedItem:
		if tail[0] != namespacesSegment {
			return nil
		}

		r.Namespace = tail[1]
		r.Resource = tail[2]
		r.Name = tail[3]

		return r
	case pathSegsNamespacedSubresource:
		// namespaces/{ns}/{resource}/{name}/{subresource}
		if tail[0] != namespacesSegment {
			return nil
		}

		r.Namespace = tail[1]
		r.Resource = tail[2]
		r.Name = tail[3]
		r.Subresource = tail[4]

		return r
	default:
		return nil
	}
}

const (
	pathSegsCoreCollection        = 2 // version + resource
	pathSegsGroupCollection       = 3 // group + version + resource
	pathSegsResourceOnly          = 1 // resource
	pathSegsResourceAndName       = 2 // resource + name
	pathSegsNamespacedCollection  = 3 // "namespaces" + ns + resource  (or  resource + name + subresource)
	pathSegsNamespacedItem        = 4 // "namespaces" + ns + resource + name
	pathSegsNamespacedSubresource = 5 // "namespaces" + ns + resource + name + subresource
)

// splitPath returns the non-empty path segments of p.
func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}

	return strings.Split(p, "/")
}
