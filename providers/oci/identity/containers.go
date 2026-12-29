package identity

import (
	"cmp"
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// State implements scope.Containers. The tenancy, which is the root compartment,
// and the configured default compartment always exist.
//
//cloudemu:nointercept the compartment check reads it on every request; its GetCompartment call takes the faults
func (m *Mock) State(_ context.Context, s scope.Scope) (scope.State, bool) {
	if m.builtIn(s.Compartment) {
		return scope.StateActive, true
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.compartments.Get(s.Compartment)
	if !ok {
		return "", false
	}

	return c.State, true
}

// builtIn reports whether id is a compartment that exists without a create.
func (m *Mock) builtIn(id string) bool { return id == m.opts.TenancyOCID || id == m.opts.CompartmentID }

// Holds implements scope.Holder with the child compartments, policies, users,
// groups and dynamic groups.
func (m *Mock) Holds(_ context.Context, in scope.Scope) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	member := func(p *principal) (scope.Scope, string) { return p.Scope, p.ID }

	return cmp.Or(
		containers.HeldByCompartment(m.compartments, in, func(c *compartment) (scope.Scope, string) {
			if c.State == scope.StateDeleted {
				return scope.Scope{}, ""
			}

			return c.Scope, c.ID
		}),
		containers.HeldByCompartment(m.policies, in, func(p *policy) (scope.Scope, string) { return p.Scope, p.ID }),
		containers.HeldByCompartment(m.users, in, member),
		containers.HeldByCompartment(m.groups, in, member),
		containers.HeldByCompartment(m.dynamicGroups, in, func(d *dynamicGroup) (scope.Scope, string) { return d.Scope, d.ID }),
	), nil
}

// markCompartment stores a state of a compartment. DELETING needs an ACTIVE one,
// and a deleted compartment frees its name.
// https://docs.oracle.com/iaas/Content/Identity/compartments/To_delete_a_compartment.htm
func (m *Mock) markCompartment(id string, st scope.State) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	c, ok := m.compartments.Get(id)
	if !ok {
		return compartmentNotFound(id)
	}

	if st == scope.StateDeleting && c.State != scope.StateActive {
		return compartmentState(c)
	}

	m.compartments.Update(id, func(edit *compartment) *compartment {
		edit.State = st
		if st == scope.StateDeleted {
			edit.Name += "." + idgen.DeletedCompartmentSuffix()
		}

		return edit
	})

	return nil
}

func compartmentNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "compartment %q not found", id)
}

func compartmentState(c *compartment) error {
	return cerrors.Newf(cerrors.FailedPrecondition, "compartment %q is %s", c.ID, c.State)
}
