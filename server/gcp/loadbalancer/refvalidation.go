package loadbalancer

import "github.com/stackshy/cloudemu/v2/services/scope"

// refInProject reports whether ref names a resource of project: it carries
// that project, or none (a bare name or a scope-relative path). An empty
// project accepts every reference.
func refInProject(ref, project string) bool {
	p := scope.FromPath(ref)

	return p == "" || project == "" || p == project
}
