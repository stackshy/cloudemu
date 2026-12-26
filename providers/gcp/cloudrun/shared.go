package cloudrun

// The server picks one of the services that share a REST path with these
// lookups, before the call the client made. They are no operation of the API, so
// an interceptor neither sees them nor changes which service answers.

// OwnsJob reports whether this store holds the named job in the project and
// location. A job created without a location is in every location.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsJob(project, location, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	j, ok := m.jobs.Get(id)

	return ok && inScope(project, location, j.Project, j.Location, j.LocationDefaulted)
}

// OwnsService reports whether this store holds the named service in the project
// and location. A service created without a location is in every location.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsService(project, location, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.services.Get(id)

	return ok && inScope(project, location, s.Project, s.Location, s.LocationDefaulted)
}

// inScope reports whether a resource stored under gotProject and gotLocation is
// the one a path names under project and location. A resource created through
// the library may carry no project. A v1 create with no regional host or
// location label (Terraform behind an endpoint override) names no region, so
// such a resource matches any location.
func inScope(project, location, gotProject, gotLocation string, defaulted bool) bool {
	return (gotProject == "" || gotProject == project) && (defaulted || gotLocation == location)
}
