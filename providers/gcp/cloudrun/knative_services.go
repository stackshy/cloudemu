package cloudrun

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	manifestAPIVersion = "serving.knative.dev/v1"
	manifestKind       = "Service"
)

// SetProjectNumbers wires the lookup of a project's number, which a v1 manifest
// may give as its namespace instead of the project ID.
func (m *Mock) SetProjectNumbers(fn func(project string) string) { m.projectNumber = fn }

// checkManifest checks that a v1 manifest describes a service, and the one the
// request addresses: name in project. See
// https://cloud.google.com/run/docs/reference/rest/v1/namespaces.services.
func (m *Mock) checkManifest(manifest *driver.ServiceManifest, project, name string) error {
	if manifest == nil {
		return nil
	}

	if manifest.APIVersion != manifestAPIVersion {
		return cerrors.Newf(cerrors.InvalidArgument, "apiVersion: Invalid value %q; it must be %q.",
			manifest.APIVersion, manifestAPIVersion)
	}

	if manifest.Kind != manifestKind {
		return cerrors.Newf(cerrors.InvalidArgument, "kind: Invalid value %q; it must be %q.", manifest.Kind, manifestKind)
	}

	if ns := manifest.Namespace; ns != "" && !m.sameProject(ns, project) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"metadata.namespace: Invalid value %q; it must be the ID or number of project %q.", ns, project)
	}

	if manifest.Name != "" && manifest.Name != name {
		return cerrors.Newf(cerrors.InvalidArgument,
			"metadata.name: Invalid value %q; it must match the service name %q in the request.", manifest.Name, name)
	}

	return nil
}

// sameProject reports whether a and b, each a project ID or number, name one
// project.
func (m *Mock) sameProject(a, b string) bool {
	return a == b || (m.projectNumber != nil && (m.projectNumber(a) == b || a == m.projectNumber(b)))
}
