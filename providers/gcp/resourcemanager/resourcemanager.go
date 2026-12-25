// Package resourcemanager holds the Cloud Resource Manager project records and
// the completed long-running operations that produced them. It has no portable
// driver; the wire handler in server/gcp/resourcemanager serves it. Keeping the
// state here, on the provider, lets persist snapshot and restore it.
//
// A project id nobody created is implicit: Get reports it ACTIVE, because every
// other GCP service in the emulator accepts any project id. A lifecycle change
// on an implicit project stores it so the change sticks.
package resourcemanager

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

const (
	// StateActive and StateDeleteRequested are the project lifecycle states.
	StateActive          = "ACTIVE"
	StateDeleteRequested = "DELETE_REQUESTED"

	// ImplicitNumber is the number every implicit project reports. GCS reports
	// the same one on its buckets.
	ImplicitNumber = "123456789012"

	// numberBase seeds generated project numbers so they look like real
	// 12-digit numbers and never collide with the implicit project's number.
	numberBase = 549260000000

	opIDBase = 1000000000
)

// Parent is a project's parent resource: an organization or a folder.
type Parent struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Project is one project record.
type Project struct {
	ID      string
	Number  string
	Name    string
	Parent  *Parent
	Labels  map[string]string
	State   string
	Created time.Time
	Updated time.Time
	Deleted time.Time
}

// Op is a completed long-running operation and the project it produced.
type Op struct {
	Kind    string // operation name prefix: pc (v1 create), cp, up, dp, ud, mp (v3)
	Project *Project
}

type state struct {
	Projects map[string]*Project `json:"projects"`
	Ops      map[string]Op       `json:"ops"`
	Seq      int64               `json:"seq"`
}

// Mock is the project store.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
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
	return state{Projects: map[string]*Project{}, Ops: map[string]Op{}}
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

func copyProject(p *Project) *Project {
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

func (m *Mock) implicit(id string) *Project {
	t := m.now()

	return &Project{ID: id, Number: ImplicitNumber, Name: id, State: StateActive, Created: t, Updated: t}
}

// lookup resolves an id or a project number. Caller holds the lock.
func (m *Mock) lookup(idOrNumber string) *Project {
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

// Get returns the project, synthesizing an ACTIVE one for an unknown id.
func (m *Mock) Get(id string) *Project {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return copyProject(m.lookup(id))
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

// Create registers a new ACTIVE project. The id stays reserved after deletion.
func (m *Mock) Create(in *Project) (*Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.st.Projects[in.ID]; ok {
		return nil, cerrors.New(cerrors.AlreadyExists, "project "+in.ID+" already exists")
	}

	m.st.Seq++
	t := m.now()

	if in.Name == "" {
		in.Name = in.ID
	}

	in.Number = fmt.Sprintf("%d", numberBase+m.st.Seq)
	in.State, in.Created, in.Updated = StateActive, t, t
	m.st.Projects[in.ID] = copyProject(in)

	return copyProject(in), nil
}

// materialize stores the implicit project so a lifecycle change can stick.
func (m *Mock) materialize(id string) *Project {
	p := m.lookup(id)
	if _, ok := m.st.Projects[p.ID]; !ok {
		m.st.Projects[p.ID] = p
	}

	return p
}

// Update applies a change to an ACTIVE project.
func (m *Mock) Update(id string, apply func(*Project)) (*Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State != StateActive {
		return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not ACTIVE: "+p.State)
	}

	apply(p)
	p.Updated = m.now()

	return copyProject(p), nil
}

// Remove moves the project to DELETE_REQUESTED. It is idempotent.
func (m *Mock) Remove(id string) *Project {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State == StateActive {
		p.State = StateDeleteRequested
		p.Deleted = m.now()
		p.Updated = p.Deleted
	}

	return copyProject(p)
}

// Undelete restores a DELETE_REQUESTED project to ACTIVE.
func (m *Mock) Undelete(id string) (*Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.materialize(id)
	if p.State != StateDeleteRequested {
		return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not in DELETE_REQUESTED state")
	}

	p.State, p.Deleted = StateActive, time.Time{}
	p.Updated = m.now()

	return copyProject(p), nil
}

// List returns the stored projects that keep accepts, in id order.
func (m *Mock) List(keep func(*Project) bool) []*Project {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*Project, 0, len(m.st.Projects))

	for _, p := range m.st.Projects {
		if keep(p) {
			out = append(out, copyProject(p))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// Record stores a completed operation and returns its resource name.
func (m *Mock) Record(rec Op) string {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.st.Seq++
	name := fmt.Sprintf("operations/%s.%d", rec.Kind, opIDBase+m.st.Seq)
	rec.Project = copyProject(rec.Project)
	m.st.Ops[name] = rec

	return name
}

// Operation returns a recorded operation by resource name.
func (m *Mock) Operation(name string) (Op, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rec, ok := m.st.Ops[name]

	return rec, ok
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
		st.Projects = map[string]*Project{}
	}

	if st.Ops == nil {
		st.Ops = map[string]Op{}
	}

	m.mu.Lock()
	m.st = st
	m.mu.Unlock()

	return nil
}
