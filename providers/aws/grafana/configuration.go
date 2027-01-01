package grafana

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// UpdateWorkspaceConfiguration replaces the workspace's configuration string and
// optionally upgrades its grafanaVersion. A nil GrafanaVersion keeps the current
// version. The computed fields are preserved; modified is bumped. Upgrading to
// Grafana 12 or later drops the workspace's API keys, which stop working there.
func (m *Mock) UpdateWorkspaceConfiguration(_ context.Context, in *driver.UpdateConfigurationInput) error {
	if err := validateConfiguration(in.Configuration); err != nil {
		return err
	}

	status := driver.StatusUpdating
	if in.GrafanaVersion != nil {
		status = driver.StatusVersionUpdating
	}

	_, err := m.changeWorkspace(in.ID, status, func(w *driver.Workspace) error {
		w.Configuration = in.Configuration

		if in.GrafanaVersion == nil {
			return nil
		}

		if err := validateUpgrade(w.GrafanaVersion, *in.GrafanaVersion); err != nil {
			return err
		}

		w.GrafanaVersion = *in.GrafanaVersion
		if majorVersion(w.GrafanaVersion) >= firstNoAPIKeyMajor {
			clear(m.accessFor(w.ID).APIKeys)
		}

		return nil
	})

	return err
}

// DescribeWorkspaceConfiguration returns the workspace's configuration string
// and grafanaVersion, both stable across reads.
func (m *Mock) DescribeWorkspaceConfiguration(_ context.Context, id string) (configuration, grafanaVersion string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	w, ok := m.lookup(id)
	if !ok {
		return "", "", notFound(id)
	}

	return w.Configuration, w.GrafanaVersion, nil
}
