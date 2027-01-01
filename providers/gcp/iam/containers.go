package iam

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the custom roles and the service accounts of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	containers.DeleteProjectKeys(in.Project, m.roles, m.deletedRoles)

	for _, name := range m.users.Keys() {
		if !strings.HasSuffix(name, "@"+in.Project+".iam.gserviceaccount.com") {
			continue
		}

		if err := m.softDeleteUser(name); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}
