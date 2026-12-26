// Package resourcemanager holds the Cloud Resource Manager project records. It
// has no portable driver; the wire handler in server/gcp/resourcemanager serves
// it. Keeping the state here, on the provider, lets persist snapshot and
// restore it. The operations of project changes go to the provider's operation
// registry.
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
	"strconv"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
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

	// OperationService is the Service of the operations Resource Manager records.
	OperationService = "cloudresourcemanager"
)

// The operations a project change can leave. Each value is the prefix of the
// operation's name. The v1 update, delete and undelete answer without an
// operation: they pass NoOperation.
const (
	NoOperation       = ""
	OperationV1Create = "pc"
	OperationCreate   = "cp"
	OperationUpdate   = "up"
	OperationDelete   = "dp"
	OperationUndelete = "ud"
	OperationMove     = "mp"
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

type state struct {
	Projects map[string]*Project `json:"projects"`
}

// Mock is the project store.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	clock config.Clock
	ops   opdriver.Recorder

	mu sync.RWMutex
	st state
}

// New returns an empty store that stamps projects with clock and records the
// operations of project changes in ops. A nil ops keeps none: the operation a
// change returns cannot be polled then.
func New(clock config.Clock, ops opdriver.Recorder) *Mock {
	return &Mock{clock: clock, ops: ops, st: newState()}
}

func newState() state {
	return state{Projects: map[string]*Project{}}
}

// nextNumber returns the next number after base. It counts on the shared id
// counter, which a snapshot saves, so a number is never handed out twice.
func nextNumber(base uint64) string {
	n, _ := strconv.ParseUint(idgen.NumericID(), 10, 64)

	return strconv.FormatUint(base+n, 10)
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
	t := m.clock.Now()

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

// Create registers a new ACTIVE project and records the operation op. The id
// stays reserved after deletion.
func (m *Mock) Create(in *Project, op string) (*Project, *opdriver.Operation, error) {
	return m.change(op, func() (*Project, error) { return m.create(in) })
}

// change runs one mutation under the lock and records the operation op with
// the project it left.
func (m *Mock) change(op string, mutate func() (*Project, error)) (*Project, *opdriver.Operation, error) {
	m.mu.Lock()

	p, err := mutate()
	if err == nil {
		p = copyProject(p)
	}

	m.mu.Unlock()

	if err != nil || op == NoOperation {
		return p, nil, err
	}

	rec, err := m.record(op, p)

	return p, rec, err
}

// record stores the operation op that left the project p.
func (m *Mock) record(op string, p *Project) (*opdriver.Operation, error) {
	result, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("resourcemanager: operation result: %w", err)
	}

	start := opdriver.Start{
		Name: "operations/" + op + "." + nextNumber(opIDBase), Kind: opdriver.KindLRO, Service: OperationService,
		Type: op, Target: "projects/" + p.ID, TargetID: p.Number, Result: result,
	}

	if m.ops == nil {
		return &opdriver.Operation{Name: start.Name, Type: op, Target: start.Target, Done: true, Result: result}, nil
	}

	rec, err := m.ops.Record(start)
	if err != nil {
		return nil, err
	}

	return &rec, nil
}

// create registers in. Caller holds the lock, as for every mutation below.
func (m *Mock) create(in *Project) (*Project, error) {
	if _, ok := m.st.Projects[in.ID]; ok {
		return nil, cerrors.New(cerrors.AlreadyExists, "project "+in.ID+" already exists")
	}

	t := m.clock.Now()

	if in.Name == "" {
		in.Name = in.ID
	}

	in.Number = m.freeNumber()
	in.State, in.Created, in.Updated = StateActive, t, t
	m.st.Projects[in.ID] = copyProject(in)

	return in, nil
}

// freeNumber returns a project number no project has. A snapshot written before
// the numbers moved to the shared id counter can hold one the counter has yet
// to reach.
func (m *Mock) freeNumber() string {
	for {
		n := nextNumber(numberBase)
		if m.lookup(n).Number != n {
			return n
		}
	}
}

// materialize stores the implicit project so a lifecycle change can stick.
func (m *Mock) materialize(id string) *Project {
	p := m.lookup(id)
	if _, ok := m.st.Projects[p.ID]; !ok {
		m.st.Projects[p.ID] = p
	}

	return p
}

// Update applies a change to an ACTIVE project and records the operation op.
func (m *Mock) Update(id, op string, apply func(*Project)) (*Project, *opdriver.Operation, error) {
	return m.change(op, func() (*Project, error) {
		p := m.materialize(id)
		if p.State != StateActive {
			return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not ACTIVE: "+p.State)
		}

		apply(p)
		p.Updated = m.clock.Now()

		return p, nil
	})
}

// Remove moves the project to DELETE_REQUESTED and records the operation op.
// It is idempotent.
func (m *Mock) Remove(id, op string) (*Project, *opdriver.Operation, error) {
	return m.change(op, func() (*Project, error) {
		p := m.materialize(id)
		if p.State == StateActive {
			p.State = StateDeleteRequested
			p.Deleted = m.clock.Now()
			p.Updated = p.Deleted
		}

		return p, nil
	})
}

// Undelete restores a DELETE_REQUESTED project to ACTIVE and records the
// operation op.
func (m *Mock) Undelete(id, op string) (*Project, *opdriver.Operation, error) {
	return m.change(op, func() (*Project, error) {
		p := m.materialize(id)
		if p.State != StateDeleteRequested {
			return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not in DELETE_REQUESTED state")
		}

		p.State, p.Deleted = StateActive, time.Time{}
		p.Updated = m.clock.Now()

		return p, nil
	})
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

// Snapshot serializes every project.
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

	m.mu.Lock()
	m.st = st
	m.mu.Unlock()

	return nil
}
