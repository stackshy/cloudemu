package containers

import (
	"context"
	"errors"
	"slices"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// mover moves the resource id, and records it in log under name.
type mover struct {
	name, id string
	err      error
	log      *[]string
}

func (m mover) CheckMove(_ context.Context, mv scope.Move) error {
	if mv.ResourceID != m.id {
		return cerrors.New(cerrors.NotFound, "not mine")
	}

	return m.err
}

func (m mover) Move(context.Context, scope.Move) error {
	*m.log = append(*m.log, m.name)

	return nil
}

type treeMover struct {
	err error
	log *[]string
}

func (m treeMover) MoveTree(context.Context, scope.Move) error {
	*m.log = append(*m.log, "tree")

	return m.err
}

func TestMoveRunsTheOwnerThenTheExtensions(t *testing.T) {
	broken, taken := errors.New("broken"), cerrors.New(cerrors.AlreadyExists, "taken")

	var log []string

	r := NewRegistry(Cascade)
	r.Register(treeMover{broken, &log})
	r.Register(treeMover{nil, &log})
	r.Register(mover{"a", "/a", nil, &log})
	r.Register(mover{"b", "/b", nil, &log})
	r.Register(mover{"c", "/c", taken, &log})

	if err := r.Move(t.Context(), scope.Move{ResourceID: "/b"}); !errors.Is(err, broken) {
		t.Errorf("move = %v, want the error of the extension", err)
	}

	if want := []string{"b", "tree", "tree"}; !slices.Equal(log, want) {
		t.Errorf("ran %q, want %q", log, want)
	}

	log = nil

	if err := r.Move(t.Context(), scope.Move{ResourceID: "/c"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("move of a refused resource = %v, want AlreadyExists", err)
	}

	if err := r.CheckMove(t.Context(), scope.Move{ResourceID: "/none"}); !cerrors.IsNotFound(err) {
		t.Errorf("check of an unknown resource = %v, want NotFound", err)
	}

	if len(log) != 0 {
		t.Errorf("a refused move ran %q", log)
	}
}
