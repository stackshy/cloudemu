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

	for _, name := range m.gen1.Keys() {
		if !containers.InProject(name, in.Project) {
			continue
		}

		m.gen1.Delete(name)

		if m.hasGen1Named(path.Base(name)) {
			continue
		}

		if err := m.DeleteFunction(ctx, path.Base(name)); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

// hasGen1Named reports whether a function of any project has the short name. The
// functions are stored by it, so the one there now belongs to that project.
func (m *Mock) hasGen1Named(short string) bool {
	return slices.ContainsFunc(m.gen1.Keys(), func(name string) bool { return path.Base(name) == short })
}
