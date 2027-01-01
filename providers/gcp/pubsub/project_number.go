package pubsub

import "github.com/stackshy/cloudemu/v2/services/scope"

// SetProjectNumberResolver lets a resource name in a request name its project
// by number. The factory calls it once, before the provider is used.
func (m *Mock) SetProjectNumberResolver(fn func(number string) (string, bool)) { m.projectID = fn }

// projectByID returns the ID of the project p names, by ID or by number.
func (m *Mock) projectByID(p string) string {
	if m.projectID == nil {
		return p
	}

	if id, ok := m.projectID(p); ok {
		return id
	}

	return p
}

// resourceRef splits a resource reference: a full name names its own project, a
// short one is in project.
func (m *Mock) resourceRef(project, ref string) (refProject, name string) {
	if p := scope.FromPath(ref); p != "" {
		project = m.projectByID(p)
	}

	return project, shortName(ref)
}
