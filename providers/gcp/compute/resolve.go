package compute

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// projectsPrefix starts a Compute Engine resource path.
const projectsPrefix = "projects/"

// ResolveInstance finds an instance by its selfLink, its resource path
// (projects/{project}/zones/{zone}/instances/{name}), its numeric id or its
// driver id, in any project.
func (m *Mock) ResolveInstance(_ context.Context, ref string) (string, error) {
	if m.instances.Has(ref) {
		return ref, nil
	}

	path := ref
	if i := strings.Index(ref, "/"+projectsPrefix); i >= 0 {
		path = ref[i+1:]
	}

	for id, inst := range m.instances.All() {
		if idgen.GCPNumericID(id) == ref || (path != "" && m.instancePath(inst) == path) {
			return id, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
}

// instancePath is the resource path of inst, empty for an instance made
// without a name or zone, which no client can address by path.
func (m *Mock) instancePath(inst *instanceData) string {
	name, zone := inst.Tags[driver.GCPNameTag], inst.Tags[gcpZoneTagKey]
	if name == "" || zone == "" {
		return ""
	}

	return projectsPrefix + m.ownerOf(inst.Tags) + "/zones/" + zone + "/instances/" + name
}
