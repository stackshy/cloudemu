package identity

import (
	"context"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ocitags"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// rootName is the name real OCI gives the tenancy when it is returned as a
// compartment.
const rootName = "root"

// pathSeparator separates compartment names in a nested path, as OCI writes
// them in a policy location ("compartment parent:child").
const pathSeparator = ":"

// compartment is a node of the compartment tree. Its scope names its parent,
// which is the tenancy for a top-level compartment.
type compartment struct {
	ID           string
	Name         string
	Description  string
	TimeCreated  string
	State        scope.State
	Scope        scope.Scope
	FreeformTags map[string]string
	DefinedTags  map[string]map[string]string
}

// CreateCompartment creates a compartment under an existing parent.
//
//cloudemu:operation workrequest
func (m *Mock) CreateCompartment(_ context.Context, spec driver.OCICompartmentSpec) (*driver.OCICompartmentInfo, error) {
	if err := checkCompartmentSpec(&spec); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateName(kindCompartment, spec.Name); err != nil {
		return nil, err
	}

	parentID := spec.ParentID
	if !m.compartmentExists(parentID) {
		return nil, cerrors.Newf(cerrors.NotFound, "parent compartment %q not found", parentID)
	}

	if _, found := m.childNamed(parentID, spec.Name); found {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"compartment %q already exists in %q", spec.Name, parentID)
	}

	c := &compartment{
		ID:           idgen.GlobalOCID(kindCompartment, m.opts.Realm),
		Name:         spec.Name,
		Description:  spec.Description,
		TimeCreated:  m.now(),
		State:        scope.StateActive,
		Scope:        scope.Scope{Compartment: parentID},
		FreeformTags: copyTags(spec.FreeformTags),
		DefinedTags:  ocitags.CloneDefined(spec.DefinedTags),
	}
	m.compartments.Set(c.ID, c)

	return toCompartmentInfo(c), nil
}

// GetCompartment returns a compartment by OCID. The tenancy is the root
// compartment and is returned even though nothing created it.
func (m *Mock) GetCompartment(_ context.Context, id string) (*driver.OCICompartmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if id == m.opts.TenancyOCID {
		return m.rootInfo(), nil
	}

	c, ok := m.compartments.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "compartment %q not found", id)
	}

	return toCompartmentInfo(c), nil
}

// ListCompartments returns the direct children of parentID, or every
// descendant when inSubtree is set.
func (m *Mock) ListCompartments(_ context.Context, parentID string, inSubtree bool) ([]driver.OCICompartmentInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.compartmentExists(parentID) {
		return nil, cerrors.Newf(cerrors.NotFound, "compartment %q not found", parentID)
	}

	all := m.compartments.SortedValues()
	out := make([]driver.OCICompartmentInfo, 0, len(all))

	for _, c := range all {
		// covers() is true for the parent itself, which a list never returns.
		if c.Scope.Matches(scope.Scope{Compartment: parentID}) ||
			(inSubtree && c.ID != parentID && m.covers(parentID, c.ID)) {
			out = append(out, *toCompartmentInfo(c))
		}
	}

	return out, nil
}

// FindCompartments implements driver.OCICompartmentFinder.
func (m *Mock) FindCompartments(ctx context.Context, filter driver.OCICompartmentFilter) ([]driver.OCICompartmentInfo, error) {
	infos, err := m.ListCompartments(ctx, filter.ParentID, filter.InSubtree)
	if err != nil {
		return nil, err
	}

	if err := checkCompartmentState(filter.LifecycleState); err != nil {
		return nil, err
	}

	return slices.DeleteFunc(infos, func(c driver.OCICompartmentInfo) bool {
		return (filter.Name != "" && c.Name != filter.Name) ||
			(filter.LifecycleState != "" && !strings.EqualFold(c.LifecycleState, filter.LifecycleState))
	}), nil
}

// UpdateCompartment applies the mutable fields of a compartment.
func (m *Mock) UpdateCompartment(
	_ context.Context, id string, upd driver.OCIUpdate,
) (*driver.OCICompartmentInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	c, ok := m.compartments.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "compartment %q not found", id)
	}

	if c.State != scope.StateActive {
		return nil, compartmentState(c)
	}

	if upd.Name != "" && upd.Name != c.Name {
		if err := validateName(kindCompartment, upd.Name); err != nil {
			return nil, err
		}

		if _, found := m.childNamed(c.Scope.Compartment, upd.Name); found {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"compartment %q already exists in %q", upd.Name, c.Scope.Compartment)
		}
	}

	var out *driver.OCICompartmentInfo

	m.compartments.Update(id, func(edit *compartment) *compartment {
		if upd.Name != "" {
			edit.Name = upd.Name
		}

		if upd.Description != "" {
			edit.Description = upd.Description
		}

		if upd.FreeformTags != nil {
			edit.FreeformTags = copyTags(upd.FreeformTags)
		}

		if upd.DefinedTags != nil {
			edit.DefinedTags = ocitags.CloneDefined(upd.DefinedTags)
		}

		out = toCompartmentInfo(edit)

		return edit
	})

	return out, nil
}

// DeleteCompartment starts the work request that deletes a compartment. OCI
// deletes only an empty one: while the compartment holds something the work
// request fails, DeleteFailure of the result says why, and the compartment is
// ACTIVE again. A deleted compartment stays readable as DELETED.
//
//cloudemu:operation workrequest
func (m *Mock) DeleteCompartment(ctx context.Context, id string) (*driver.OCICompartmentInfo, error) {
	accepted := false
	failed := m.holders.Delete(ctx, scope.Scope{Compartment: id}, func(st scope.State) error {
		err := m.markCompartment(id, st)
		accepted = accepted || err == nil

		return err
	})

	if !accepted {
		return nil, failed
	}

	out, err := m.GetCompartment(ctx, id)
	if err != nil {
		return nil, err
	}

	if failed != nil {
		out.DeleteFailure = cerrors.Message(failed)
	}

	return out, nil
}

// AddHolder makes the resources of h keep their compartment from being deleted.
func (m *Mock) AddHolder(h scope.Holder) { m.holders.Register(h) }

// compartmentExists reports whether id names an ACTIVE compartment.
func (m *Mock) compartmentExists(id string) bool {
	if m.builtIn(id) {
		return true
	}

	c, ok := m.compartments.Get(id)

	return ok && c.State == scope.StateActive
}

// childNamed returns the child compartment of parentID with the given name.
func (m *Mock) childNamed(parentID, name string) (*compartment, bool) {
	for _, c := range m.compartments.SortedValues() {
		if c.Scope.Compartment == parentID && strings.EqualFold(c.Name, name) {
			return c, true
		}
	}

	return nil, false
}

// covers reports whether target is ancestor or one of its descendants. This is
// where compartmentIdInSubtree and policy locations resolve ancestry; the
// scope package matches exactly on purpose and never walks the tree.
func (m *Mock) covers(ancestor, target string) bool {
	if ancestor == "" || target == "" {
		return false
	}

	// A chain of distinct compartments cannot be longer than the store, so a
	// longer walk means a cycle. Nothing reparents a compartment today; the
	// bound is what keeps a future move operation from looping forever.
	for id, steps := target, m.compartments.Len(); id != "" && steps >= 0; steps-- {
		if id == ancestor {
			return true
		}

		c, ok := m.compartments.Get(id)
		if !ok {
			return false
		}

		id = c.Scope.Compartment
	}

	return false
}

// resolvePath walks a colon-separated compartment path down from base.
func (m *Mock) resolvePath(base, path string) (string, bool) {
	current := base

	for _, name := range strings.Split(path, pathSeparator) {
		name = strings.TrimSpace(name)
		if name == "" {
			return "", false
		}

		c, ok := m.childNamed(current, name)
		if !ok {
			return "", false
		}

		current = c.ID
	}

	return current, true
}

// rootInfo describes the tenancy as OCI's root compartment.
func (m *Mock) rootInfo() *driver.OCICompartmentInfo {
	return &driver.OCICompartmentInfo{
		ID:             m.opts.TenancyOCID,
		Name:           rootName,
		Description:    "root compartment",
		LifecycleState: lifecycleActive,
		FreeformTags:   map[string]string{},
	}
}

func toCompartmentInfo(c *compartment) *driver.OCICompartmentInfo {
	return &driver.OCICompartmentInfo{
		ID:             c.ID,
		ParentID:       c.Scope.Compartment,
		Name:           c.Name,
		Description:    c.Description,
		TimeCreated:    c.TimeCreated,
		LifecycleState: string(c.State),
		FreeformTags:   copyTags(c.FreeformTags),
		DefinedTags:    ocitags.CloneDefined(c.DefinedTags),
	}
}
