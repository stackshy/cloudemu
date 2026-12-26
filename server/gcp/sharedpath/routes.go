package sharedpath

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// Routes declares one route per path template of service, each narrowed by owns.
func Routes(service string, owns func(*http.Request) bool, templates ...string) []server.Route {
	routes := make([]server.Route, 0, len(templates))

	for _, t := range templates {
		routes = append(routes, server.Route{Service: service, Match: server.Match{Template: t}, Owns: owns})
	}

	return routes
}

// ProjectRoutes declares the v1 collections of a project that only service
// serves.
func ProjectRoutes(service string, owns func(*http.Request) bool, collections ...string) []server.Route {
	return Routes(service, owns, below("/v1/projects/{project}/", collections)...)
}

// LocationRoutes declares the v1 collections of a location that only service
// serves.
func LocationRoutes(service string, owns func(*http.Request) bool, collections ...string) []server.Route {
	return Routes(service, owns, below("/v1/projects/{project}/locations/{location}/", collections)...)
}

// ComputeRoutes declares resource types of the compute API, in every scope.
func ComputeRoutes(owns func(*http.Request) bool, types ...string) []server.Route {
	return Routes(Compute, owns, below(gcprest.BasePrefix+"projects/{project}/**/", types)...)
}

// below returns the template of each collection under parent and everything
// below it.
func below(parent string, collections []string) []string {
	templates := make([]string, 0, len(collections))
	for _, c := range collections {
		templates = append(templates, parent+c+"/**")
	}

	return templates
}
