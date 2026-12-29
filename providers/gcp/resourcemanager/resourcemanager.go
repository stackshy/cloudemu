// Package resourcemanager holds the Cloud Resource Manager project records.
// The operations of project changes go to the provider's operation registry.
//
// A project exists once it is created. The provider's own project, the ones of
// config.WithGCPProjects and the public image projects exist from the start.
package resourcemanager

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// numberBase seeds generated project numbers so they look like real
	// 12-digit numbers and never collide with a preset project's number.
	numberBase = 549260000000
)

var _ driver.ResourceManager = (*Mock)(nil)

type state struct {
	Projects map[string]*driver.Project `json:"projects"`
	Liens    map[string]*driver.Lien    `json:"liens"` // by name
}

// DefaultNetworks gives a new project its default network.
type DefaultNetworks interface {
	CreateDefaultNetwork(ctx context.Context, project string)
}

// Mock is the project store.
type Mock struct {
	networks DefaultNetworks
	opts     *config.Options
	clock    config.Clock
	ops      opdriver.Store
	members  *containers.Registry

	mu sync.RWMutex
	st state
}

// New returns a store that holds the projects of o and keeps the operations of
// project changes in ops.
func New(o *config.Options, ops opdriver.Store) *Mock {
	m := &Mock{
		opts: o, clock: o.Clock, ops: ops, members: containers.NewRegistry(containers.SoftDelete), st: newState(),
	}
	m.addPresets(&m.st)
	m.members.Register(m)

	return m
}

// SetDefaultNetworks wires the networking provider in. The projects that exist
// from the start get their network now, the others when they are created.
func (m *Mock) SetDefaultNetworks(n DefaultNetworks) {
	m.networks = n

	for _, p := range m.list(func(*driver.Project) bool { return true }) {
		n.CreateDefaultNetwork(context.Background(), p.ID)
	}
}

func newState() state {
	return state{Projects: map[string]*driver.Project{}, Liens: map[string]*driver.Lien{}}
}

// nextNumber returns the next number after base. It counts on the shared id
// counter, which a snapshot saves, so a number is never handed out twice.
func nextNumber(base uint64) string {
	n, _ := strconv.ParseUint(idgen.NumericID(), 10, 64)

	return strconv.FormatUint(base+n, 10)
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

// lookup resolves an id or a project number of a project that exists. Caller
// holds the lock.
func (m *Mock) lookup(idOrNumber string) (*driver.Project, error) {
	p := m.stored(idOrNumber)
	if p == nil {
		p = imageProject(idOrNumber)
	}

	if p == nil || m.expired(p) {
		return nil, driver.ProjectNotFound(idOrNumber)
	}

	return p, nil
}

func (m *Mock) stored(idOrNumber string) *driver.Project {
	if p, ok := m.st.Projects[idOrNumber]; ok {
		return p
	}

	// A saved project can share the number of the provider's own, which goes first.
	if p := m.st.Projects[m.opts.ProjectID]; p != nil && p.Number == idOrNumber {
		return p
	}

	for _, p := range m.st.Projects {
		if p.Number == idOrNumber {
			return p
		}
	}

	return nil
}

// GetProject returns the project, also while it is pending deletion.
func (m *Mock) GetProject(_ context.Context, id string) (*driver.Project, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, err := m.lookup(id)
	if err != nil {
		return nil, err
	}

	return copyProject(p), nil
}

// GetAncestry returns the project and its parent, bottom up.
func (m *Mock) GetAncestry(_ context.Context, id string) ([]driver.ResourceID, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, err := m.lookup(id)
	if err != nil {
		return nil, err
	}

	out := []driver.ResourceID{{Type: "project", ID: p.ID}}

	if p.Parent != nil {
		out = append(out, *p.Parent)
	}

	return out, nil
}

// NumberForID returns the project number of id, for the services that name a
// project by its number, or "" when there is no such project.
func (m *Mock) NumberForID(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if p := m.stored(id); p != nil {
		return p.Number
	}

	return ""
}

// IDForNumber returns the ID of a stored project with the given project number.
func (m *Mock) IDForNumber(number string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if p := m.stored(number); p != nil && p.Number == number {
		return p.ID, true
	}

	return "", false
}

// CreateProject registers a new ACTIVE project, which gets a default network.
// The id stays reserved after deletion.
//
//cloudemu:operation lro
func (m *Mock) CreateProject(ctx context.Context, in *driver.CreateProjectInput) (*driver.Project, error) {
	if err := validateCreate(in); err != nil {
		return nil, err
	}

	p, err := m.addProject(in)
	if err != nil {
		return nil, err
	}

	if m.networks != nil {
		lifecycle.Defer(ctx, func(ctx context.Context) { m.networks.CreateDefaultNetwork(ctx, p.ID) })
	}

	return p, nil
}

func (m *Mock) addProject(in *driver.CreateProjectInput) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.st.Projects[in.ID]; ok || imageProject(in.ID) != nil {
		return nil, cerrors.New(cerrors.AlreadyExists, "project "+in.ID+" already exists")
	}

	t := m.clock.Now()

	name := in.Name
	if name == "" {
		name = in.ID
	}

	p := &driver.Project{
		ID: in.ID, Number: nextNumber(numberBase), Name: name, Parent: in.Parent, Labels: in.Labels,
		State: driver.StateActive, Created: t, Updated: t,
	}
	m.st.Projects[in.ID] = copyProject(p)

	return copyProject(p), nil
}

// UpdateProject changes the name and labels of an ACTIVE project.
//
//cloudemu:operation lro
func (m *Mock) UpdateProject(_ context.Context, id string, in *driver.UpdateProjectInput) (*driver.Project, error) {
	if err := validateUpdate(id, in); err != nil {
		return nil, err
	}

	return m.change(id, func(p *driver.Project) {
		if in.Name != nil && masked(in.Mask, driver.FieldDisplayName) {
			p.Name = *in.Name
		}

		if in.Labels != nil && masked(in.Mask, driver.FieldLabels) {
			p.Labels = maps.Clone(*in.Labels)
		}
	})
}

// MoveProject puts an ACTIVE project under parent.
//
//cloudemu:operation lro
func (m *Mock) MoveProject(_ context.Context, id string, parent driver.ResourceID) (*driver.Project, error) {
	if parent.ID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "destinationParent is required")
	}

	return m.change(id, func(p *driver.Project) { p.Parent = &parent })
}

// change applies a change to an ACTIVE project.
func (m *Mock) change(id string, apply func(*driver.Project)) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p, err := m.mutable(id)
	if err != nil {
		return nil, err
	}

	if p.State != driver.StateActive {
		return nil, notActive(p)
	}

	apply(p)
	p.Updated = m.clock.Now()

	return copyProject(p), nil
}

func notActive(p *driver.Project) error {
	return cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not ACTIVE: "+p.State)
}

// DeleteProject moves the project to DELETE_REQUESTED. It is idempotent. A
// project with a lien stays.
//
//cloudemu:operation lro
func (m *Mock) DeleteProject(ctx context.Context, id string) (*driver.Project, error) {
	var out *driver.Project

	err := m.members.Delete(ctx, scope.Scope{Project: id}, func(st scope.State) error {
		var err error

		out, err = m.requestDelete(id, st)

		return err
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

// UndeleteProject restores a DELETE_REQUESTED project to ACTIVE.
//
//cloudemu:operation lro
func (m *Mock) UndeleteProject(_ context.Context, id string) (*driver.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	p, err := m.mutable(id)
	if err != nil {
		return nil, err
	}

	if p.State != driver.StateDeleteRequested {
		return nil, cerrors.New(cerrors.FailedPrecondition, "project "+p.ID+" is not in DELETE_REQUESTED state")
	}

	p.State, p.Deleted = driver.StateActive, time.Time{}
	p.Updated = m.clock.Now()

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
		if !m.expired(p) && keep(p) {
			out = append(out, copyProject(p))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out
}

// Snapshot serializes every project and lien.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(m.st)
}

// Restore loads state captured by Snapshot. A preset project the snapshot does
// not know is added, so the provider's own project always exists.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	st := newState()
	if err := json.Unmarshal(seg.State, &st); err != nil {
		return fmt.Errorf("resourcemanager: parse snapshot: %w", err)
	}

	if st.Projects == nil {
		st.Projects = map[string]*driver.Project{}
	}

	if st.Liens == nil {
		st.Liens = map[string]*driver.Lien{}
	}

	m.addPresets(&st)

	m.mu.Lock()
	m.st = st
	m.mu.Unlock()

	return nil
}
