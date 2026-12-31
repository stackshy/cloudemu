package containers

import (
	"context"
	"errors"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// CheckMove reports why the resource of mv cannot move. It is NotFound when no
// member that can move resources has it.
func (r *Registry) CheckMove(ctx context.Context, mv scope.Move) error {
	_, err := r.moverOf(ctx, mv)

	return err
}

// Move moves one resource to another resource group, and then what other
// services keep on it. The owner of the groups marks both as moving first.
func (r *Registry) Move(ctx context.Context, mv scope.Move) error {
	owner, err := r.moverOf(ctx, mv)
	if err != nil {
		return err
	}

	if err := owner.Move(ctx, mv); err != nil {
		return err
	}

	errs := make([]error, 0, len(r.treeMovers))
	for _, t := range r.treeMovers {
		errs = append(errs, t.MoveTree(ctx, mv))
	}

	return errors.Join(errs...)
}

func (r *Registry) moverOf(ctx context.Context, mv scope.Move) (scope.Mover, error) {
	for _, m := range r.movers {
		err := m.CheckMove(ctx, mv)
		if err == nil {
			return m, nil
		}

		if !cerrors.IsNotFound(err) {
			return nil, err
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "no service has the resource %q", mv.ResourceID)
}
