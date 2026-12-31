package resourcemanager

import (
	"context"
	"hash/fnv"
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// retention is how long a deleted project can be restored.
	// https://cloud.google.com/resource-manager/docs/delete-restore-projects
	retention = 30 * 24 * time.Hour

	presetNumberBase  = 400000000000
	presetNumberRange = 100000000000
)

// imageProjects returns the projects Google publishes Compute Engine images in.
// Everyone can read them and nobody lists them as their own.
// https://cloud.google.com/compute/docs/images/os-details
func imageProjects() []string {
	return []string{"debian-cloud", "ubuntu-os-cloud", "cos-cloud", "windows-cloud", "rhel-cloud", "rocky-linux-cloud", "centos-cloud"}
}

func imageProject(idOrNumber string) *driver.Project {
	for _, id := range imageProjects() {
		if n := presetNumber(id); id == idOrNumber || n == idOrNumber {
			return &driver.Project{ID: id, Number: n, Name: id, State: driver.StateActive}
		}
	}

	return nil
}

// presetNumber derives the number of a project that exists from the start from
// its id, so it is the same in every run and takes no number from the id counter.
func presetNumber(id string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))

	return strconv.FormatUint(presetNumberBase+h.Sum64()%presetNumberRange, 10)
}

// addPresets adds the preset projects st does not have.
func (m *Mock) addPresets(st *state) {
	now := m.clock.Now()

	for i, id := range append([]string{m.opts.ProjectID}, m.opts.GCPProjects...) {
		if _, ok := st.Projects[id]; ok || id == "" {
			continue
		}

		number := presetNumber(id)
		if i == 0 && !st.hasNumber(driver.DefaultProjectNumber) {
			number = driver.DefaultProjectNumber
		}

		st.Projects[id] = &driver.Project{ID: id, Number: number, Name: id, State: driver.StateActive, Created: now, Updated: now}
	}
}

func (st *state) hasNumber(number string) bool {
	for _, p := range st.Projects {
		if p.Number == number {
			return true
		}
	}

	return false
}

// State reports the state of the project s names by id or number.
//
//cloudemu:nointercept the project check reads it on every request; a Resource Manager fault must not break them
func (m *Mock) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, err := m.lookup(s.Project)
	if err != nil {
		return "", false
	}

	return scope.State(p.State), true
}

// AddPurger makes the resources s keeps in a project go with it.
func (m *Mock) AddPurger(s scope.Purger) { m.members.Register(s) }

// TickPhase implements config.TickPhaser: a purge comes after what the services
// do in the same tick.
func (*Mock) TickPhase() int { return config.TickPhaseSettle }

// Tick deletes the resources of every project whose time to be restored is
// over. The record stays, since nobody gets the project id again.
func (m *Mock) Tick(ctx context.Context, _ time.Time) bool {
	due := m.overdue()
	if len(due) == 0 {
		return false
	}

	scopes := make([]scope.Scope, 0, len(due))
	for _, id := range due {
		scopes = append(scopes, scope.Scope{Project: id})
	}

	if err := m.members.PurgeDue(ctx, scopes); err != nil {
		return true // the next tick tries again
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, id := range due {
		if p := m.st.Projects[id]; p != nil {
			p.State = string(scope.StateDeleted)
		}
	}

	return true
}

// overdue returns the ids of the projects to purge, sorted.
func (m *Mock) overdue() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []string

	for id, p := range m.st.Projects {
		if p.State == driver.StateDeleteRequested && m.expired(p) {
			out = append(out, id)
		}
	}

	slices.Sort(out)

	return out
}

// expired reports whether the time to restore a deleted project is over.
func (m *Mock) expired(p *driver.Project) bool {
	if p.State == string(scope.StateDeleted) {
		return true
	}

	return p.State == driver.StateDeleteRequested && !m.clock.Now().Before(p.Deleted.Add(retention))
}

// mutable is lookup for a change: the image projects are Google's.
func (m *Mock) mutable(id string) (*driver.Project, error) {
	p, err := m.lookup(id)
	if err != nil {
		return nil, err
	}

	if slices.Contains(imageProjects(), p.ID) && m.st.Projects[p.ID] == nil {
		return nil, cerrors.New(cerrors.PermissionDenied, "The caller does not have permission")
	}

	return p, nil
}

// requestDelete marks an ACTIVE project st and returns it.
func (m *Mock) requestDelete(id string, st scope.State) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p, err := m.mutable(id)
	if err != nil {
		return nil, err
	}

	if p.State == driver.StateActive {
		p.State = string(st)
		p.Deleted = m.clock.Now()
		p.Updated = p.Deleted
	}

	return copyProject(p), nil
}
