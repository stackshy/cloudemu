package cloudlogging

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	rmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// SetProjects wires the lookup of the projects that exist, so entries for
// another one are refused.
func (m *Mock) SetProjects(projects scope.Containers) {
	m.projects = projects
}

// checkProjects returns, by index, the entries of a write whose log is in a
// project that does not exist or is pending deletion. Logs of organizations, folders and billing accounts are
// not checked, and a malformed log name is left to the entry checks.
func (m *Mock) checkProjects(ctx context.Context, req *driver.WriteEntriesRequest) map[int]error {
	if m.projects == nil {
		return nil
	}

	refused := map[int]error{}

	for i := range req.Entries {
		parent, _, ok := splitLogName(cmp.Or(req.Entries[i].LogName, req.LogName))
		if !ok || strings.Contains(parent, "/") {
			continue
		}

		if err := rmdriver.CheckProject(ctx, m.projects, parent); err != nil {
			refused[i] = errors.Newf(errors.PermissionDenied, "Permission denied on resource project %s.", parent)
		}
	}

	return refused
}
