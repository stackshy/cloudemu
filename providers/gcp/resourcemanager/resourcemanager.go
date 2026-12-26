// Package resourcemanager holds the Cloud Resource Manager project records and
// the completed long-running operations that produced them.
//
// A project id nobody created is implicit: it reads ACTIVE, because every
// other GCP service in the emulator accepts any project id. A lifecycle change
// on an implicit project stores it so the change sticks.
package resourcemanager

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const (
	// numberBase seeds generated project numbers so they look like real
	// 12-digit numbers and never collide with the implicit project's number.
	numberBase = 549260000000

	opIDBase = 1000000000
)

var _ driver.ResourceManager = (*Mock)(nil)

type state struct {
	Projects map[string]*driver.Project  `json:"projects"`
	Ops      map[string]driver.Operation `json:"ops"`
	Seq      int64                       `json:"seq"`
}

// Mock is the project store.
type Mock struct {
	mu  sync.RWMutex
	st  state
	now func() time.Time
}

// New returns an empty store.
func New() *Mock {
	return &Mock{st: newState(), now: time.Now}
}

func newState() state {
	return state{Projects: map[string]*driver.Project{}, Ops: map[string]driver.Operation{}}
}

// SetClock makes timestamps follow clk.
func (m *Mock) SetClock(clk config.Clock) {
	if clk == nil {
		return
	}

	m.mu.Lock()
	m.now = clk.Now
	m.mu.Unlock()
}

func copyProject(p *driver.Project) *driver.Project {
	cp := *p

	if p.Parent != nil {
		par := *p.Parent
		cp.Parent = &par
	}

	if p.Labels != nil {
		cp.Labels = make(map[string]string, len(p.Labels))
		for k, v := range p.Labels {
			cp.Labels[k] = v
		}
	}

	return &cp
}

func (m *Mock) implicit(id string) *driver.Project {
	t := m.now()

	return &driver.Project{ID: id, Number: driver.ImplicitProjectNumber, Name: id, State: driver.StateActive, Created: t, Updated: t}
}

// lookup resolves an id or a project number. Caller holds the lock.
func (m *Mock) lookup(idOrNumber string) *driver.Project {
	if p, ok := m.st.Projects[idOrNumber]; ok {
		return p
	}

	for _, p := range m.st.Projects {
		if p.Number == idOrNumber {
			return p
		}
	}

	return m.implicit(idOrNumber)
}

// GetProject returns the project, synthesizing an ACTIVE one for an unknown id.
func (m *Mock) GetProject(_ context.Context, id string) (*driver.Project, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return copyProject(m.lookup(id)), nil
}

// GetAncestry returns the project and its parent, bottom up.
func (m *Mock) GetAncestry(_ context.Context, id string) ([]driver.ResourceID, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.lookup(id)
	out := []driver.ResourceID{{Type: "project", ID: p.ID}}

	if p.Parent != nil {
		out = append(out, *p.Parent)
	}

	return out, nil
}

// NumberForID returns the project number of id, for the services that name a
// project by its number.
func (m *Mock) NumberForID(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.lookup(id).Number
}

// IDForNumber returns the ID of a stored project with the given project number.
// Implicit projects are not stored and are not matched here.
func (m *Mock) IDForNumber(number string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range m.st.Projects {
		if p.Number == number {
			return p.ID, true
		}
	}

	return "", false
}

// CreateProject registers a new ACTIVE project. The id stays reserved after
// deletion.
func (m *Mock) CreateProject(_ context.Context, in *driver.CreateProjectInput) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.st.Projects[in.ID]; ok {
		return nil, cerrors.New(cerrors.AlreadyExists, "project "+in.ID+" already exists")
	}

	m.st.Seq++
	t := m.now()

	name := in.Name
	if name == "" {
		name = in.ID
	}

	p := &driver.Project{
		ID: in.ID, Number: fmt.Sprintf("%d", numberBase+m.st.Seq), Name: name, Parent: in.Parent, Labels: in.Labels,
		State: driver.StateActive, Created: t, Updated: t,
	}
	m.st.Projects[in.ID] = copyProject(p)

	return copyProject(p), nil
}

// materialize stores the implicit project so a lifecycle change can stick.
func (m *Mock) materialize(id string) *driver.Project {
	p := m.lookup(id)
	if _, ok := m.st.Projects[p.ID]; !ok {
		m.st.Projects[p.ID] = p
	}

	return p
}

// UpdateProject changes the name and labels of an ACTIVE project.
func (m *Mock) UpdateProject(_ context.Context, id string, in *driver.UpdateProjectInput) (*driver.Project, error) {
	return m.change(id, func(p *driver.Project) {
		if in.Name != nil {
			p.Name = *in.Name
		}

		if in.Labels != nil {
			p.Labels = maps.Clone(*in.Labels)
		}
	})
}

// MoveProject puts an ACTIVE project under parent.
func (m *Mock) MoveProject(_ context.Context, id string, parent driver.ResourceID) (*driver.Project, error) {
	return m.change(id, func(p *driver.Project) { p.Parent = &parent })
}

// change applies a change to an ACTIVE project.
func (m *Mock) change(id string, apply func(*driver.Project)) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State != driver.StateActive {
		return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not ACTIVE: "+p.State)
	}

	apply(p)
	p.Updated = m.now()

	return copyProject(p), nil
}

// DeleteProject moves the project to DELETE_REQUESTED. It is idempotent.
func (m *Mock) DeleteProject(_ context.Context, id string) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State == driver.StateActive {
		p.State = driver.StateDeleteRequested
		p.Deleted = m.now()
		p.Updated = p.Deleted
	}

	return copyProject(p), nil
}

// UndeleteProject restores a DELETE_REQUESTED project to ACTIVE.
func (m *Mock) UndeleteProject(_ context.Context, id string) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State != driver.StateDeleteRequested {
		return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not in DELETE_REQUESTED state")
	}

	p.State, p.Deleted = driver.StateActive, time.Time{}
	p.Updated = m.now()

	return copyProject(p), nil
}

// ListProjects returns the stored projects in selects, in id order.
func (m *Mock) ListProjects(_ context.Context, in *driver.ListProjectsInput) ([]*driver.Project, error) {
	terms := strings.Fields(in.Filter)

	return m.list(func(p *driver.Project) bool {
		if in.ActiveOnly && p.State != driver.StateActive {
			return false
		}

		if in.Parent != nil && (p.Parent == nil || *p.Parent != *in.Parent) {
			return false
		}

		return matchTerms(p, terms)
	}), nil
}

// SearchProjects returns the stored projects query matches, in id order.
func (m *Mock) SearchProjects(_ context.Context, query string) ([]*driver.Project, error) {
	terms := strings.Fields(query)

	return m.list(func(p *driver.Project) bool { return matchTerms(p, terms) }), nil
}

// list returns the stored projects that keep accepts, in id order.
func (m *Mock) list(keep func(*driver.Project) bool) []*driver.Project {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*driver.Project, 0, len(m.st.Projects))

	for _, p := range m.st.Projects {
		if keep(p) {
			out = append(out, copyProject(p))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// RecordOperation stores a completed operation and returns its resource name.
//
//cloudemu:nointercept records the outcome of the intercepted project write; no Resource Manager operation
func (m *Mock) RecordOperation(_ context.Context, op driver.Operation) string {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.st.Seq++
	name := fmt.Sprintf("operations/%s.%d", op.Kind, opIDBase+m.st.Seq)
	op.Project = copyProject(op.Project)
	m.st.Ops[name] = op

	return name
}

// GetOperation returns a recorded operation by resource name.
func (m *Mock) GetOperation(_ context.Context, name string) (driver.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	op, ok := m.st.Ops[name]
	if !ok {
		return driver.Operation{}, cerrors.New(cerrors.NotFound, "operation "+name+" not found")
	}

	op.Project = copyProject(op.Project)

	return op, nil
}

// Snapshot serializes every project and operation.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(m.st)
}

// Restore loads state captured by Snapshot.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	st := newState()
	if err := json.Unmarshal(seg.State, &st); err != nil {
		return fmt.Errorf("resourcemanager: parse snapshot: %w", err)
	}

	if st.Projects == nil {
		st.Projects = map[string]*driver.Project{}
	}

	if st.Ops == nil {
		st.Ops = map[string]driver.Operation{}
	}

	m.mu.Lock()
	m.st = st
	m.mu.Unlock()

	return nil
}
