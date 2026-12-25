package grafana

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// defaultGrafanaVersion is the version of a workspace that does not request
// one: the API defaults to the latest supported version. It is stored at create,
// so a workspace keeps its version when this moves on.
const defaultGrafanaVersion = "13.2"

// Major versions that change how the workspace HTTP API is authenticated.
const (
	firstServiceAccountMajor = 9  // service accounts need Grafana 9 or later
	firstNoAPIKeyMajor       = 12 // API keys are removed in Grafana 12
)

// allVersions lists the released versions, oldest first. The first one can no
// longer be created.
func allVersions() []string {
	return []string{"8.4", "9.4", "10.4", "12.4", defaultGrafanaVersion}
}

// supportedVersions lists the versions CreateWorkspace accepts.
func supportedVersions() []string {
	return allVersions()[1:]
}

// upgradeTargets returns the versions a workspace can be upgraded to. AWS
// documents each in-place upgrade as a step to the next version.
func upgradeTargets(current string) []string {
	versions := allVersions()

	i := slices.Index(versions, current)
	if i < 0 || i == len(versions)-1 {
		return nil
	}

	return versions[i+1 : i+2]
}

func majorVersion(version string) int {
	major, _, _ := strings.Cut(version, ".")

	n, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}

	return n
}

// validateUpgrade checks that a workspace on current can move to target.
// Repeating the current version is not a change.
func validateUpgrade(current, target string) error {
	if target == current {
		return nil
	}

	targets := upgradeTargets(current)
	if slices.Contains(targets, target) {
		return nil
	}

	return validation("grafanaVersion", "workspace version %s cannot be updated to %q, available versions: [%s]",
		current, target, strings.Join(targets, ", "))
}

// ListVersions lists the versions CreateWorkspace supports, or the versions the
// given workspace can be upgraded to.
func (m *Mock) ListVersions(_ context.Context, workspaceID string, page driver.Page) (
	versions []string, nextToken string, err error,
) {
	versions = supportedVersions()

	if workspaceID != "" {
		m.mu.RLock()
		defer m.mu.RUnlock()

		w, ok := m.lookup(workspaceID)
		if !ok {
			return nil, "", notFound(workspaceID)
		}

		versions = upgradeTargets(w.GrafanaVersion)
	}

	start, end, next := paginate(len(versions), page)

	return versions[start:end], next, nil
}
