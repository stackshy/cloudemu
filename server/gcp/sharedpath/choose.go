package sharedpath

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
)

// Group is a path that several services serve in Google Cloud on hosts of their
// own. On the emulator's one port only the request's shape and the resources
// each service holds tell them apart, so the services declare one route each,
// with the same keys, and the router asks them in turn.
type Group struct {
	name     string
	template string
	owns     func(*http.Request) bool
}

// Shared is the group of a collection under a project's location, on every API
// version, such as clusters (GKE, AlloyDB and Managed Kafka) or instances
// (Memorystore, Filestore, Data Fusion and Secure Source Manager).
func Shared(collection string) Group {
	return Group{
		name:     "gcp-shared-" + collection,
		template: "/{version}/projects/{project}/locations/{location}/" + collection + "/**",
	}
}

// LocationOperations is the group of the operations of a location. Each service
// serves the ones it started.
func LocationOperations() Group { return Shared("operations") }

// Locations is the group of a project's locations and the verbs on one.
func Locations() Group {
	return Group{name: "gcp-shared-locations", template: "/{version}/projects/{project}/locations/{location?}"}
}

// CollectionVerbs is the group of the custom verbs on a whole collection of a
// location, such as functions:generateUploadUrl.
func CollectionVerbs() Group {
	return Group{
		name:     "gcp-shared-collection-verbs",
		template: "/{version}/projects/{project}/locations/{location}/{collection}",
		owns:     func(r *http.Request) bool { return strings.Contains(r.URL.Path, ":") },
	}
}

// RootOperations is the group of the operations without a project.
func RootOperations() Group {
	return Group{name: "gcp-shared-root-operations", template: "/{version}/operations/**"}
}

// ProjectInstances is the group of the instances of a project: Cloud Spanner
// and Cloud SQL.
func ProjectInstances() Group {
	return Group{name: "gcp-shared-project-instances", template: "/v1/projects/{project}/instances/**"}
}

// ProjectVerbs is the group of one project and the verbs on it, such as
// showEffectiveAutokeyConfig of Cloud KMS.
func ProjectVerbs() Group {
	return Group{name: "gcp-shared-project", template: "/v1/projects/{project}"}
}

// Choose returns the route of one member of g. The router gives a request to
// the first member, in the order of the server's handlers, whose claims accepts
// it. claims may look at stored state, but only through the provider's route
// probes: they skip the interceptor chain, so an injected fault or a recorder
// neither changes which service answers nor sees a call the client did not make.
func (g Group) Choose(service string, claims func(*http.Request) bool) server.Route {
	return server.Route{
		Service: service,
		Match:   server.Match{Template: g.template},
		Owns:    g.owns,
		Group:   g.name,
		Probe:   claims,
	}
}
