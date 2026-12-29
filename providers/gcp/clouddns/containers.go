package clouddns

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the zones with their records, and the policies of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	gone, err := m.zones.DeleteWhere(func(_ string, z driver.ZoneInfo) (bool, error) { return z.Scope.Project == in.Project, nil })
	if err != nil {
		return err
	}

	m.recMu.Lock()
	defer m.recMu.Unlock()

	for _, id := range gone {
		m.changes.Delete(id)

		if _, err := m.records.DeleteWhere(func(key string, _ driver.RecordInfo) (bool, error) {
			return strings.HasPrefix(key, id+":"), nil
		}); err != nil {
			return err
		}
	}

	m.extMu.Lock()
	defer m.extMu.Unlock()

	containers.DeleteProjectKeys(in.Project, m.policies, m.responsePolicies, m.rules)

	return nil
}
