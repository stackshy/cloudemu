package cloudrun

import (
	"context"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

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

	return slices.ContainsFunc(m.jobs.SortedValues(), func(j *driver.Job) bool {
		return j.Name == id && inScope(project, location, j.Project, j.Location, j.LocationDefaulted)
	})
}

// OwnsService reports whether this store holds the named service in the project
// and location. A service created without a location is in every location.
//
//cloudemu:nointercept route probe
func (m *Mock) OwnsService(project, location, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.serviceInScope(project, location, id) != nil
}

// ServiceNameInScope is the full name of the service OwnsService reports.
//
//cloudemu:nointercept route probe
func (m *Mock) ServiceNameInScope(project, location, id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s := m.serviceInScope(project, location, id)
	if s == nil {
		return "", false
	}

	return fullName(s.Project, s.Location, "services", s.Name), true
}

// GetTriggerService returns the service an Eventarc destination names. A
// trigger of project reaches only services of that project, and a service made
// without a region answers for every region.
//
//cloudemu:name GetService
func (m *Mock) GetTriggerService(ctx context.Context, project, region, service string) (*driver.Service, error) {
	switch {
	case strings.Contains(service, "/"):
		if named := parseRef(service, "", "").project; named != "" && named != project {
			return nil, notFound("service", lastSegment(service))
		}
	case region == "":
		ctx = scope.WithProject(ctx, project)
	default:
		name, ok := m.ServiceNameInScope(project, region, service)
		if !ok {
			name = fullName(project, region, "services", service)
		}

		service = name
	}

	return m.GetService(ctx, service)
}

// JobNameInScope is ServiceNameInScope for a job.
//
//cloudemu:nointercept route probe
func (m *Mock) JobNameInScope(project, location, id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if j, ok := m.jobs.Get(resourceRef{project, location, id}.key()); ok {
		return fullName(j.Project, j.Location, "jobs", j.Name), true
	}

	for _, j := range m.jobs.SortedValues() {
		if j.Name == id && inScope(project, location, j.Project, j.Location, j.LocationDefaulted) {
			return fullName(j.Project, j.Location, "jobs", j.Name), true
		}
	}

	return "", false
}

func fullName(project, location, collection, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + collection + "/" + id
}

// serviceInScope returns the service OwnsService reports, or nil. The caller
// holds mu.
func (m *Mock) serviceInScope(project, location, id string) *driver.Service {
	if s, ok := m.services.Get(resourceRef{project, location, id}.key()); ok {
		return s
	}

	all := m.services.SortedValues()

	i := slices.IndexFunc(all, func(s *driver.Service) bool {
		return s.Name == id && inScope(project, location, s.Project, s.Location, s.LocationDefaulted)
	})
	if i < 0 {
		return nil
	}

	return all[i]
}

// inScope reports whether a resource stored under gotProject and gotLocation is
// the one a path names under project and location. A resource created through
// the library may carry no project. A v1 create with no regional host or
// location label (Terraform behind an endpoint override) names no region, so
// such a resource matches any location.
func inScope(project, location, gotProject, gotLocation string, defaulted bool) bool {
	return (gotProject == "" || gotProject == project) && (defaulted || gotLocation == location)
}
