// Package serviceusage is the in-memory backend of Service Usage: which Google
// APIs a project has enabled.
//
// Every API CloudEmu serves is enabled in a new project, and the other public
// APIs are disabled. The state is a record: a call to a disabled API still
// works. Dependencies between services are not modeled, so a disable is never
// refused because another service needs it.
package serviceusage

import (
	"context"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/serviceusage/catalog"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/serviceusage/driver"
)

var _ driver.ServiceUsage = (*Mock)(nil)

// Projects is what Resource Manager answers about a project, by id or number.
type Projects interface {
	scope.Containers
	GetProject(ctx context.Context, idOrNumber string) (*rmdriver.Project, error)
}

// Mock holds the services whose state in a project is not the default one.
type Mock struct {
	projects Projects

	mu sync.RWMutex
	// states holds, by project id and service name, whether a service is
	// enabled.
	states map[string]map[string]bool
}

// New returns a backend in which every one of projects has the default services.
func New(projects Projects) *Mock {
	return &Mock{projects: projects, states: map[string]map[string]bool{}}
}

// project returns the id and the number of the project called idOrNumber, or
// an error when it does not exist or is pending deletion.
func (m *Mock) project(ctx context.Context, idOrNumber string) (id, number string, err error) {
	err = rmdriver.CheckProject(ctx, m.projects, idOrNumber)
	if err != nil {
		return "", "", err
	}

	p, err := m.projects.GetProject(ctx, idOrNumber)
	if err != nil {
		return "", "", err
	}

	return p.ID, p.Number, nil
}

// find returns the catalog places of names without duplicates, or an error
// that lists the names that are no service.
func (*Mock) find(names ...string) ([]int, error) {
	out := make([]int, 0, len(names))

	var unknown driver.UnknownServices

	for _, name := range names {
		i, ok := catalog.Find(name)

		switch {
		case !ok:
			unknown = append(unknown, name)
		case !slices.Contains(out, i):
			out = append(out, i)
		}
	}

	if len(unknown) > 0 {
		return nil, cerrors.NewReason(cerrors.PermissionDenied, driver.ReasonServiceNotFound,
			"Not found or permission denied for service(s): "+strings.Join(unknown, ",")+".").WithDetails(unknown)
	}

	return out, nil
}

// enabled reports the state of a service. Caller holds the lock.
func (m *Mock) enabled(project string, a catalog.API) bool {
	if on, ok := m.states[project][a.Name]; ok {
		return on
	}

	return a.Served
}

// service renders a. Caller holds the lock.
func (m *Mock) service(project, number string, a catalog.API) driver.Service {
	s := driver.Service{Project: number, Name: a.Name, Title: a.Title, State: driver.StateDisabled}
	if m.enabled(project, a) {
		s.State = driver.StateEnabled
	}

	return s
}

// GetService returns a service and its state in project.
func (m *Mock) GetService(ctx context.Context, project, service string) (*driver.Service, error) {
	out, err := m.get(ctx, project, service)
	if err != nil {
		return nil, err
	}

	return &out[0], nil
}

// BatchGetServices returns up to MaxBatchGet services of project.
func (m *Mock) BatchGetServices(ctx context.Context, project string, names []string) ([]driver.Service, error) {
	if len(names) == 0 || len(names) > driver.MaxBatchGet {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "names must have between 1 and %d services, got %d", driver.MaxBatchGet, len(names))
	}

	id, _, err := m.project(ctx, project)
	if err != nil {
		return nil, err
	}

	services := make([]string, 0, len(names))

	for _, name := range names {
		rest, ok := strings.CutPrefix(name, "projects/")
		parent, service, found := strings.Cut(rest, "/services/")

		if !ok || !found || strings.Contains(service, "/") {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid service name %q", name)
		}

		if owner, _, err := m.project(ctx, parent); err != nil || owner != id {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "service %q is not of the parent projects/%s", name, project)
		}

		services = append(services, service)
	}

	return m.get(ctx, project, services...)
}

func (m *Mock) get(ctx context.Context, project string, services ...string) ([]driver.Service, error) {
	id, number, err := m.project(ctx, project)
	if err != nil {
		return nil, err
	}

	found, err := m.find(services...)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.render(id, number, found), nil
}

// render returns the services at the catalog places. Caller holds the lock.
func (m *Mock) render(project, number string, places []int) []driver.Service {
	out := make([]driver.Service, 0, len(places))
	for _, i := range places {
		out = append(out, m.service(project, number, catalog.At(i)))
	}

	return out
}

// EnableService enables a service in project.
//
//cloudemu:operation lro
func (m *Mock) EnableService(ctx context.Context, project, service string) (*driver.Change, error) {
	return m.enable(ctx, project, service)
}

// BatchEnableServices enables up to MaxBatchEnable services in project.
//
//cloudemu:operation lro
func (m *Mock) BatchEnableServices(ctx context.Context, project string, services []string) (*driver.Change, error) {
	if len(services) == 0 || len(services) > driver.MaxBatchEnable {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"serviceIds must have between 1 and %d services, got %d", driver.MaxBatchEnable, len(services))
	}

	return m.enable(ctx, project, services...)
}

func (m *Mock) enable(ctx context.Context, project string, services ...string) (*driver.Change, error) {
	id, number, err := m.project(ctx, project)
	if err != nil {
		return nil, err
	}

	found, err := m.find(services...)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	changed := false

	for _, i := range found {
		if a := catalog.At(i); !m.enabled(id, a) {
			m.set(id, a, true)

			changed = true
		}
	}

	return &driver.Change{Services: m.render(id, number, found), Changed: changed}, nil
}

// DisableService disables an enabled service in a project.
//
//cloudemu:operation lro
func (m *Mock) DisableService(ctx context.Context, in driver.DisableServiceInput) (*driver.Change, error) {
	switch in.CheckIfServiceHasUsage {
	case "", "CHECK_IF_SERVICE_HAS_USAGE_UNSPECIFIED", "SKIP", "CHECK":
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid checkIfServiceHasUsage %q", in.CheckIfServiceHasUsage)
	}

	id, number, err := m.project(ctx, in.Project)
	if err != nil {
		return nil, err
	}

	found, err := m.find(in.Service)
	if err != nil {
		return nil, err
	}

	a := catalog.At(found[0])

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.enabled(id, a) {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "The service %s is not enabled for project %s.", a.Name, number)
	}

	m.set(id, a, false)

	return &driver.Change{Services: m.render(id, number, found), Changed: true}, nil
}

// set stores the state of a service, or drops it when it is the default one.
// Caller holds the lock.
func (m *Mock) set(project string, a catalog.API, on bool) {
	if on == a.Served {
		delete(m.states[project], a.Name)

		if len(m.states[project]) == 0 {
			delete(m.states, project)
		}

		return
	}

	if m.states[project] == nil {
		m.states[project] = map[string]bool{}
	}

	m.states[project][a.Name] = on
}
