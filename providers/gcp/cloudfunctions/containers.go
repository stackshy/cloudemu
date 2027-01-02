package cloudfunctions

import (
	"context"
	"path"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the functions of the project.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for _, name := range m.gen2.Keys() {
		if !containers.InProject(name, in.Project) {
			continue
		}

		if _, err := m.DeleteGen2Function(ctx, name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	// Metadata goes first, so a bare id is seen as free once the last function
	// of that id has gone.
	for _, name := range m.gen1.Keys() {
		if !containers.InProject(name, in.Project) {
			continue
		}

		m.gen1.Delete(name)

		// Only a function stored by its bare id is left: a bare id would also
		// reach a function of another project.
		if m.funcs.Has(name) || !m.funcs.Has(path.Base(name)) || m.hasGen1Named(path.Base(name)) {
			continue
		}

		if err := m.DeleteFunction(ctx, path.Base(name)); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	// A function stored under its resource name belongs to that project alone.
	for _, name := range m.funcs.Keys() {
		if !functionResourcePattern.MatchString(name) || !containers.InProject(name, in.Project) {
			continue
		}

		if err := m.DeleteFunction(ctx, name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

// hasGen1Named reports whether a function of any project has the short name. One
// created by its bare id is stored by it, so it belongs to that project then.
func (m *Mock) hasGen1Named(short string) bool {
	return slices.ContainsFunc(m.gen1.Keys(), func(name string) bool { return path.Base(name) == short })
}
