// Package containers deletes containers (Azure resource groups, GCP projects,
// OCI compartments) together with what the services keep in them.
package containers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Policy is what a cloud does with the resources of a container it deletes.
type Policy int

const (
	// Cascade deletes them, as Azure does with a resource group.
	Cascade Policy = iota
	// BlockIfNonEmpty refuses the delete, as OCI does with a compartment.
	BlockIfNonEmpty
	// SoftDelete keeps them until the container is purged, as GCP does with a
	// project.
	SoftDelete
)

// Registry holds the services that keep resources in one kind of container. It
// is filled while the provider is built and only read after that.
type Registry struct {
	policy     Policy
	holders    []scope.Holder
	purgers    []scope.Purger
	validators []scope.Validator
	extensions []scope.ExtensionMember
	movers     []scope.Mover
	treeMovers []scope.TreeMover
	guards     []scope.DeleteGuard
	owner      scope.Containers
}

// NewRegistry returns a registry without members.
func NewRegistry(p Policy) *Registry { return &Registry{policy: p} }

// Register adds m in every role it implements: the owner of the containers
// (scope.Containers), a scope.DeleteGuard, a scope.Holder, a scope.Purger,
// a scope.Mover, a scope.ExtensionMember, a scope.TreeMover or a scope.Validator.
func (r *Registry) Register(m any) {
	if o, ok := m.(scope.Containers); ok {
		r.owner = o
	}

	if g, ok := m.(scope.DeleteGuard); ok {
		r.guards = append(r.guards, g)
	}

	if h, ok := m.(scope.Holder); ok {
		r.holders = append(r.holders, h)
	}

	if v, ok := m.(scope.Validator); ok {
		r.validators = append(r.validators, v)
	}

	if e, ok := m.(scope.ExtensionMember); ok {
		r.extensions = append(r.extensions, e)
	}

	if mv, ok := m.(scope.Mover); ok {
		r.movers = append(r.movers, mv)
	}

	if t, ok := m.(scope.TreeMover); ok {
		r.treeMovers = append(r.treeMovers, t)
	}

	if p, ok := m.(scope.Purger); ok {
		r.purgers = append(r.purgers, p)
		// Stable, so members of one phase run in the order they joined.
		slices.SortStableFunc(r.purgers, func(a, b scope.Purger) int { return cmp.Compare(phase(a), phase(b)) })
	}
}

func phase(m scope.Purger) int {
	if p, ok := m.(scope.PurgePhaser); ok {
		return p.PurgePhase()
	}

	return scope.PurgePhaseDefault
}

// Delete deletes the container s by the policy, unless a guard refuses. mark stores a state of the
// container; it takes and releases the owner's lock itself, because the members
// are called between two marks and may read the container. When a member fails
// the container is marked active again and the error is returned.
func (r *Registry) Delete(ctx context.Context, s scope.Scope, mark func(scope.State) error) error {
	for _, g := range r.guards {
		if err := g.CheckDelete(ctx, s); err != nil {
			return err
		}
	}

	if r.policy == SoftDelete {
		return mark(scope.StateDeleteRequested)
	}

	if err := mark(scope.StateDeleting); err != nil {
		return err
	}

	run := r.purge
	if r.policy == BlockIfNonEmpty {
		run = r.empty
	}

	if err := run(ctx, s); err != nil {
		return errors.Join(err, mark(scope.StateActive))
	}

	return mark(scope.StateDeleted)
}

// PurgeDue deletes what the members keep in the containers due, whose retention
// is over.
func (r *Registry) PurgeDue(ctx context.Context, due []scope.Scope) error {
	errs := make([]error, 0, len(due))
	for _, s := range due {
		errs = append(errs, r.purge(ctx, s))
	}

	return errors.Join(errs...)
}

// purge runs every member, also after one fails: what can be deleted is. What
// other services keep on the deleted resources and on the group goes too.
func (r *Registry) purge(ctx context.Context, s scope.Scope) error {
	collecting, purgeExtensions := r.collectDeleted(ctx)

	var errs []error

	for _, m := range r.purgers {
		if err := m.Purge(collecting, s); err != nil {
			errs = append(errs, err)
		}
	}

	errs = append(errs, purgeExtensions())

	if err := errors.Join(errs...); err != nil || s.ResourceGroup == "" {
		return err
	}

	return r.PurgeExtensions(ctx, "/subscriptions/"+s.Subscription+"/resourceGroups/"+s.ResourceGroup)
}

func (r *Registry) empty(ctx context.Context, s scope.Scope) error {
	for _, h := range r.holders {
		id, err := h.Holds(ctx, s)
		if err != nil {
			return fmt.Errorf("read the resources of the container: %w", err)
		}

		if id != "" {
			return cerrors.Newf(cerrors.FailedPrecondition, "the container still holds %s", id)
		}
	}

	return nil
}

// Validate returns an error that names every resource in a container that does
// not exist.
func (r *Registry) Validate(ctx context.Context) error {
	if r.owner == nil {
		return nil
	}

	var orphans []string
	for _, v := range r.validators {
		orphans = append(orphans, v.Orphans(ctx, r.owner)...)
	}

	if len(orphans) == 0 {
		return nil
	}

	slices.Sort(orphans)

	return cerrors.Newf(cerrors.FailedPrecondition, "resources without a container: %s", strings.Join(orphans, ", "))
}
