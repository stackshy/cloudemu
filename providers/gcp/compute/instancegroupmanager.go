package compute

import (
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var _ driver.GCPInstanceGroupManagerReader = (*Mock)(nil)

// InstanceGroupManager is the record of a managed instance group (MIG).
type InstanceGroupManager = driver.GCPInstanceGroupManager

// migKey scopes a managed instance group by its project and its zone or
// region, since MIG names are unique per project and scope (the same name in
// two zones or two projects is two groups). Zone and region names never
// collide (us-central1-a vs us-central1).
func migKey(project, scope, name string) string {
	return project + "/" + scope + "/" + name
}

// orDefault returns project, or the configured default project when empty.
func (m *Mock) orDefault(project string) string {
	if project == "" {
		return m.opts.ProjectID
	}

	return project
}

// The size field of an insert or patch body and the size parameter of a resize,
// as errors name them.
const (
	fieldTargetSize = "resource.targetSize"
	fieldResizeSize = "size"
)

// validateTargetSize rejects a negative group size; zero scales the group in to
// no instances.
func validateTargetSize(field string, size int) error {
	if size >= 0 {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': '%d'. Must be greater than or equal to 0", field, size)
}

// CreateInstanceGroupManagerGCP registers a zonal MIG, rejecting a duplicate
// name in the same zone. Used by the compute wire handler's insert route
// (google_compute_instance_group_manager / instanceGroupManagers.insert).
//
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) CreateInstanceGroupManagerGCP(igm InstanceGroupManager) error {
	if err := ValidateResourceName(igm.Name); err != nil {
		return err
	}

	if igm.Scope() == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance group manager zone or region is required")
	}

	if err := validateTargetSize(fieldTargetSize, igm.TargetSize); err != nil {
		return err
	}

	if igm.CreatedAt == "" {
		igm.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	igm.Spec = append(json.RawMessage(nil), igm.Spec...)
	igm.Project = m.orDefault(igm.Project)

	key := migKey(igm.Project, igm.Scope(), igm.Name)
	taken := cerrors.Newf(cerrors.AlreadyExists, "instance group manager %q already exists in %q", igm.Name, igm.Scope())

	if m.migs.Has(key) {
		return taken
	}

	if m.instanceGroups != nil {
		if err := m.instanceGroups.ClaimGCPManagedInstanceGroup(igm.Project, igm.Scope(), igm.Name); err != nil {
			return err
		}
	}

	if !m.migs.SetIfAbsent(key, igm) {
		return taken
	}

	return nil
}

// SetInstanceGroups wires the load balancer service that owns the instance group
// names, so a group that exists there or that a backend service uses is respected.
func (m *Mock) SetInstanceGroups(groups lbdriver.GCPManagedInstanceGroups) {
	m.instanceGroups = groups
}

// setInstanceGroup records that the instance group of a MIG exists or is gone.
func (m *Mock) setInstanceGroup(project, scope, name string, exists bool) {
	if m.instanceGroups != nil {
		m.instanceGroups.SetGCPManagedInstanceGroup(project, scope, name, exists)
	}
}

// UpsertInstanceGroupManagerGCP creates or overwrites a MIG, preserving the
// original creation timestamp on an update. It is the idempotent write GKE uses
// to keep a node pool's backing MIG targetSize in sync with the pool's node
// count, so a repeated reconcile (cluster create, pool create, pool resize)
// never errors on an already-present group.
//
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) UpsertInstanceGroupManagerGCP(igm InstanceGroupManager) {
	if igm.Name == "" || igm.Zone == "" {
		return
	}

	igm.Project = m.orDefault(igm.Project)

	if existing, ok := m.migs.Get(migKey(igm.Project, igm.Zone, igm.Name)); ok && existing.CreatedAt != "" {
		igm.CreatedAt = existing.CreatedAt
	}

	if igm.CreatedAt == "" {
		igm.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	m.setInstanceGroup(igm.Project, igm.Zone, igm.Name, true)
	m.migs.Set(migKey(igm.Project, igm.Zone, igm.Name), igm)
}

// GetInstanceGroupManagerGCP returns a MIG by project, zone (or region) and
// name. An empty project is the default project.
func (m *Mock) GetInstanceGroupManagerGCP(project, scope, name string) (InstanceGroupManager, bool) {
	igm, ok := m.migs.Get(migKey(m.orDefault(project), scope, name))
	if ok {
		igm.Spec = append(json.RawMessage(nil), igm.Spec...)
	}

	return igm, ok
}

// ListInstanceGroupManagersGCP returns every MIG of project in the given zone
// or region.
func (m *Mock) ListInstanceGroupManagersGCP(project, scope string) []InstanceGroupManager {
	all := m.migs.All()
	out := make([]InstanceGroupManager, 0, len(all))
	project = m.orDefault(project)

	for _, igm := range all {
		if igm.Project == project && igm.Scope() == scope {
			igm.Spec = append(json.RawMessage(nil), igm.Spec...)
			out = append(out, igm)
		}
	}

	return out
}

// AllInstanceGroupManagersGCP returns every MIG of project across all zones,
// for aggregatedList.
func (m *Mock) AllInstanceGroupManagersGCP(project string) []InstanceGroupManager {
	all := m.migs.All()
	out := make([]InstanceGroupManager, 0, len(all))
	project = m.orDefault(project)

	for _, igm := range all {
		if igm.Project == project {
			out = append(out, igm)
		}
	}

	return out
}

// DeleteInstanceGroupManagerGCP removes a MIG and its instance group even when a
// backend service uses it. A missing group is a no-op. It is the cleanup GKE runs
// when a node pool is deleted.
func (m *Mock) DeleteInstanceGroupManagerGCP(project, zone, name string) error {
	project = m.orDefault(project)

	m.migs.Delete(migKey(project, zone, name))
	m.setInstanceGroup(project, zone, name, false)

	return nil
}

// DeleteUnusedInstanceGroupManagerGCP removes a MIG and its instance group
// (instanceGroupManagers.delete). It returns NotFound when there is no such MIG
// and FailedPrecondition when a backend service uses its instance group.
func (m *Mock) DeleteUnusedInstanceGroupManagerGCP(project, scope, name string) error {
	project = m.orDefault(project)
	key := migKey(project, scope, name)
	missing := cerrors.Newf(cerrors.NotFound, "The resource 'instanceGroupManagers/%s' was not found", name)

	if !m.migs.Has(key) {
		return missing
	}

	// Retiring first keeps the name taken, and the group out of reach of a new
	// backend service, until the MIG is gone.
	if m.instanceGroups != nil {
		if err := m.instanceGroups.RetireGCPManagedInstanceGroup(project, scope, name); err != nil {
			return err
		}
	}

	if !m.migs.Delete(key) {
		return missing
	}

	m.setInstanceGroup(project, scope, name, false)

	return nil
}

// PatchInstanceGroupManagerGCP applies an update (instanceGroupManagers.patch)
// to the group's targetSize, base name, template and stored spec. Returns
// NotFound when the group does not exist.
//
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) PatchInstanceGroupManagerGCP(project, scope, name string, patched InstanceGroupManager) error {
	if err := validateTargetSize(fieldTargetSize, patched.TargetSize); err != nil {
		return err
	}

	updated := m.migs.Update(migKey(m.orDefault(project), scope, name), func(igm InstanceGroupManager) InstanceGroupManager {
		igm.TargetSize = patched.TargetSize
		igm.BaseInstanceName = patched.BaseInstanceName
		igm.InstanceTemplate = patched.InstanceTemplate
		igm.Spec = append(json.RawMessage(nil), patched.Spec...)

		return igm
	})

	if !updated {
		return cerrors.Newf(cerrors.NotFound, "instance group manager %q not found in %q", name, scope)
	}

	return nil
}

// ResizeInstanceGroupManagerGCP sets a MIG's targetSize (instanceGroupManagers.
// resize / setTargetSize). Returns NotFound when the group does not exist.
func (m *Mock) ResizeInstanceGroupManagerGCP(project, zone, name string, size int) error {
	if err := validateTargetSize(fieldResizeSize, size); err != nil {
		return err
	}

	updated := m.migs.Update(migKey(m.orDefault(project), zone, name), func(igm InstanceGroupManager) InstanceGroupManager {
		igm.TargetSize = size
		return igm
	})

	if !updated {
		return cerrors.Newf(cerrors.NotFound, "instance group manager %q not found in zone %q", name, zone)
	}

	return nil
}
