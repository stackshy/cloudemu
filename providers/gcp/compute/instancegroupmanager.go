package compute

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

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

// zoneSuffix ends a zone name and no region name.
var zoneSuffix = regexp.MustCompile(`-(?:[a-z]|ai\d+[a-z])$`)

// The size field of an insert or patch body and the size parameter of a resize,
// as errors name them.
const (
	fieldTargetSize = "resource.targetSize"
	fieldResizeSize = "size"
)

// checkTargetSize rejects a negative group size; zero scales the group in to no
// instances.
func checkTargetSize(field string, size int) error {
	if size >= 0 {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field '%s': '%d'. Must be greater than or equal to 0", field, size)
}

// InstanceGroupNames owns the names of the instance groups that managed instance
// groups create, which they share with the unmanaged instance groups. The load
// balancer provider implements it: one lock covers these names, the unmanaged
// groups and the backends of backend services. scope is a zone or region name.
type InstanceGroupNames interface {
	// ClaimGCPManagedInstanceGroup takes the name for a new managed group,
	// returning AlreadyExists when any instance group has it.
	ClaimGCPManagedInstanceGroup(project, scope, name string) error
	// RetireGCPManagedInstanceGroup starts the delete of a managed group. It
	// returns FailedPrecondition when a backend service uses the group, and
	// NotFound when there is none or its delete has started. The name stays taken,
	// and no backend service can use it, until SetGCPManagedInstanceGroup.
	RetireGCPManagedInstanceGroup(project, scope, name string) error
	// RegisterGCPManagedInstanceGroup records a managed group that needs no
	// claim first, returning AlreadyExists when an unmanaged group has the name.
	RegisterGCPManagedInstanceGroup(project, scope, name string) error
	// SetGCPManagedInstanceGroup makes a claimed group usable once its manager
	// exists, or frees the name of a group whose manager is gone.
	SetGCPManagedInstanceGroup(project, scope, name string, exists bool)
	// HasGCPManagedInstanceGroup reports whether the name is taken for a managed
	// group.
	HasGCPManagedInstanceGroup(project, scope, name string) bool
}

// SetInstanceGroups wires the load balancer service that owns the instance group
// names, so a group that exists there or that a backend service uses is respected.
//
//cloudemu:nointercept wiring between services, no operation
func (m *Mock) SetInstanceGroups(groups InstanceGroupNames) {
	m.instanceGroups = groups
}

// setInstanceGroup records that the instance group of a MIG exists or is gone.
func (m *Mock) setInstanceGroup(project, location, name string, exists bool) {
	if m.instanceGroups != nil {
		m.instanceGroups.SetGCPManagedInstanceGroup(project, location, name, exists)
	}
}

// checkNewInstanceGroupManager checks the zone or region, the name and the size
// of a new group.
func (m *Mock) checkNewInstanceGroupManager(ctx context.Context, igm *driver.GCPInstanceGroupManager) error {
	if err := m.checkScope(scope.WithProject(ctx, m.orDefault(igm.Project)), igm.Zone, igm.Region); err != nil {
		return err
	}

	if err := driver.ValidateGCPResourceName(igm.Name); err != nil {
		return err
	}

	if err := checkTargetSize(fieldTargetSize, igm.TargetSize); err != nil {
		return err
	}

	return nil
}

// ValidateRestored refuses a restored managed instance group whose instance
// group name the load balancer service does not hold: no backend service could
// use it and it could not be deleted.
//
//cloudemu:nointercept a check of a restore, no operation
func (m *Mock) ValidateRestored(context.Context) error {
	if m.instanceGroups == nil {
		return nil
	}

	all := m.migs.All()
	for _, key := range slices.Sorted(maps.Keys(all)) {
		igm := all[key]
		if !m.instanceGroups.HasGCPManagedInstanceGroup(igm.Project, igm.Scope(), igm.Name) {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"compute instance group manager %q has no instance group in the loadbalancer state", key)
		}
	}

	return nil
}

// CreateInstanceGroupManagerGCP registers a zonal MIG, rejecting a duplicate
// name in the same zone. Used by the compute wire handler's insert route
// (google_compute_instance_group_manager / instanceGroupManagers.insert).
//
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
//cloudemu:operation compute
func (m *Mock) CreateInstanceGroupManagerGCP(ctx context.Context, igm driver.GCPInstanceGroupManager) error {
	if igm.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance group manager name required")
	}

	// A caller of the Go API can leave the body and the template out.
	if len(igm.Spec) > 0 && igm.InstanceTemplate == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonRequired,
			"Required field 'instanceTemplate' not specified: set instanceTemplate or versions[].instanceTemplate")
	}

	if igm.Scope() == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance group manager zone or region is required")
	}

	if err := m.checkNewInstanceGroupManager(ctx, &igm); err != nil {
		return err
	}

	if igm.CreatedAt == "" {
		igm.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	igm.Spec = append(json.RawMessage(nil), igm.Spec...)
	igm.Project = m.orDefault(igm.Project)
	igm.NodePool = false

	if err := m.claimInstanceGroup(&igm); err != nil {
		return err
	}

	return m.storeInstanceGroupManager(&igm)
}

func errManagerTaken(igm *driver.GCPInstanceGroupManager) error {
	return cerrors.Newf(cerrors.AlreadyExists, "instance group manager %q already exists in %q", igm.Name, igm.Scope())
}

// claimInstanceGroup checks the templates of a new MIG and takes the name of its
// instance group. It holds no lock, because it calls the load balancer service.
func (m *Mock) claimInstanceGroup(igm *driver.GCPInstanceGroupManager) error {
	if err := m.checkTemplatesExist(igm); err != nil {
		return err
	}

	if m.migs.Has(migKey(igm.Project, igm.Scope(), igm.Name)) {
		return errManagerTaken(igm)
	}

	if m.instanceGroups == nil {
		return nil
	}

	return m.instanceGroups.ClaimGCPManagedInstanceGroup(igm.Project, igm.Scope(), igm.Name)
}

// storeInstanceGroupManager stores a MIG whose name was claimed. When a template
// was deleted since the claim, it gives the name back.
func (m *Mock) storeInstanceGroupManager(igm *driver.GCPInstanceGroupManager) error {
	m.groupNames.Lock()
	defer m.groupNames.Unlock()

	key := migKey(igm.Project, igm.Scope(), igm.Name)

	if err := m.storeIfTemplatesExist(igm); err != nil {
		if !m.migs.Has(key) {
			m.setInstanceGroup(igm.Project, igm.Scope(), igm.Name, false)
		}

		return err
	}

	// Backend services can use the group from here on.
	err := m.useInstanceGroup(igm.Project, igm.Scope(), igm.Name)
	if err != nil {
		m.migs.Delete(key)
	}

	return err
}

// useInstanceGroup makes the claimed name of a stored MIG usable. An upsert and
// a delete since the claim free the name, so it is registered again then, which
// fails when an unmanaged group took it. The caller holds m.groupNames.
func (m *Mock) useInstanceGroup(project, location, name string) error {
	if m.instanceGroups == nil {
		return nil
	}

	if !m.instanceGroups.HasGCPManagedInstanceGroup(project, location, name) {
		return m.instanceGroups.RegisterGCPManagedInstanceGroup(project, location, name)
	}

	m.setInstanceGroup(project, location, name, true)

	return nil
}

// storeIfTemplatesExist checks the templates and stores the MIG in one step
// under the template lock, so a template being deleted is never referenced.
func (m *Mock) storeIfTemplatesExist(igm *driver.GCPInstanceGroupManager) error {
	m.templateUse.Lock()
	defer m.templateUse.Unlock()

	if err := m.checkTemplatesExist(igm); err != nil {
		return err
	}

	if !m.migs.SetIfAbsent(migKey(igm.Project, igm.Scope(), igm.Name), *igm) {
		return errManagerTaken(igm)
	}

	return nil
}

// UpsertInstanceGroupManagerGCP creates or overwrites a MIG, preserving the
// original creation timestamp on an update. It is the idempotent write GKE uses
// to keep a node pool's backing MIG targetSize in sync with the pool's node
// count, so a repeated reconcile (cluster create, pool create, pool resize)
// never errors on a group a node pool made. It returns AlreadyExists when an
// unmanaged group or a MIG no node pool made has the name, and Aborted while the
// MIG is being deleted; no MIG is stored then.
//
//cloudemu:nointercept a step of the GKE call that changes the node pool; no Compute Engine operation
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) UpsertInstanceGroupManagerGCP(_ context.Context, igm driver.GCPInstanceGroupManager) error {
	if igm.Name == "" || igm.Zone == "" {
		return nil
	}

	igm.Project = m.orDefault(igm.Project)
	igm.NodePool = true

	m.groupNames.Lock()
	defer m.groupNames.Unlock()

	existing, found := m.migs.Get(migKey(igm.Project, igm.Zone, igm.Name))
	if found && existing.CreatedAt != "" {
		igm.CreatedAt = existing.CreatedAt
	}

	if igm.CreatedAt == "" {
		igm.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	if m.instanceGroups != nil {
		if err := m.instanceGroups.RegisterGCPManagedInstanceGroup(igm.Project, igm.Zone, igm.Name); err != nil {
			return err
		}
	}

	// Registering came first: it answers for a MIG that is being deleted.
	if found && !existing.NodePool {
		return errManagerTaken(&igm)
	}

	m.migs.Set(migKey(igm.Project, igm.Zone, igm.Name), igm)

	return nil
}

// GetInstanceGroupManagerGCP returns a MIG by project, zone (or region) and
// name. An empty project is the default project.
func (m *Mock) GetInstanceGroupManagerGCP(_ context.Context, project, scope, name string) (*driver.GCPInstanceGroupManager, error) {
	igm, ok := m.migs.Get(migKey(m.orDefault(project), scope, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance group manager %q not found in %q", name, scope)
	}

	igm.Spec = slices.Clone(igm.Spec)

	return &igm, nil
}

// ListInstanceGroupManagersGCP returns every MIG of project in the given zone
// or region.
func (m *Mock) ListInstanceGroupManagersGCP(_ context.Context, project, location string) ([]driver.GCPInstanceGroupManager, error) {
	if _, region := driver.FindGCPRegion(location); !region && !driver.KnownGCPZone(location) {
		collection := "/regions/"
		if zoneSuffix.MatchString(location) {
			collection = "/zones/"
		}

		return nil, notFoundAt("projects/" + m.orDefault(project) + collection + location)
	}

	return m.migsOf(project, func(igm *driver.GCPInstanceGroupManager) bool { return igm.Scope() == location }), nil
}

// AllInstanceGroupManagersGCP returns every MIG of project across all zones,
// for aggregatedList.
func (m *Mock) AllInstanceGroupManagersGCP(_ context.Context, project string) ([]driver.GCPInstanceGroupManager, error) {
	return m.migsOf(project, func(*driver.GCPInstanceGroupManager) bool { return true }), nil
}

// migsOf returns copies of the groups of project that keep accepts.
func (m *Mock) migsOf(project string, keep func(*driver.GCPInstanceGroupManager) bool) []driver.GCPInstanceGroupManager {
	all := m.migs.All()
	out := make([]driver.GCPInstanceGroupManager, 0, len(all))
	project = m.orDefault(project)

	for _, igm := range all {
		if igm.Project == project && keep(&igm) {
			igm.Spec = slices.Clone(igm.Spec)
			out = append(out, igm)
		}
	}

	return out
}

// DeleteInstanceGroupManagerGCP removes a MIG and its instance group even when a
// backend service uses it. A missing group is a no-op.
//
//cloudemu:operation compute
func (m *Mock) DeleteInstanceGroupManagerGCP(_ context.Context, project, zone, name string) error {
	project = m.orDefault(project)

	m.groupNames.Lock()
	defer m.groupNames.Unlock()

	// Only the caller that removed the MIG frees its name: a create for the same
	// name may hold the claim now.
	if m.migs.Delete(migKey(project, zone, name)) {
		m.setInstanceGroup(project, zone, name, false)
	}

	return nil
}

// DeleteNodePoolInstanceGroupGCP is the cleanup GKE runs for a node pool. It
// removes the MIG like DeleteInstanceGroupManagerGCP, but only when a node pool
// made it: another caller's MIG with the name stays.
//
//cloudemu:name DeleteInstanceGroupManagerGCP
func (m *Mock) DeleteNodePoolInstanceGroupGCP(_ context.Context, project, zone, name string) error {
	project = m.orDefault(project)
	key := migKey(project, zone, name)

	m.groupNames.Lock()
	defer m.groupNames.Unlock()

	if igm, ok := m.migs.Get(key); ok && igm.NodePool && m.migs.Delete(key) {
		m.setInstanceGroup(project, zone, name, false)
	}

	return nil
}

// DeleteUnusedInstanceGroupManagerGCP removes a MIG and its instance group
// (instanceGroupManagers.delete). It returns NotFound when there is no such MIG
// and FailedPrecondition when a backend service uses its instance group.
//
//cloudemu:operation compute
func (m *Mock) DeleteUnusedInstanceGroupManagerGCP(_ context.Context, project, location, name string) error {
	project = m.orDefault(project)
	key := migKey(project, location, name)
	missing := cerrors.Newf(cerrors.NotFound, "The resource 'instanceGroupManagers/%s' was not found", name)

	m.groupNames.Lock()
	defer m.groupNames.Unlock()

	if !m.migs.Has(key) {
		return missing
	}

	// Retiring first keeps the name taken, and the group out of reach of a new
	// backend service, until the MIG is gone.
	if m.instanceGroups != nil {
		if err := m.instanceGroups.RetireGCPManagedInstanceGroup(project, location, name); err != nil {
			return err
		}
	}

	m.migs.Delete(key)
	m.setInstanceGroup(project, location, name, false)

	return nil
}

// UpdateInstanceGroupManagerGCP applies an update (instanceGroupManagers.patch)
// to a group: edit builds the new targetSize, base name, template and stored
// spec from the current group, and the result is stored once the templates it
// names exist. It runs under the template lock, so a template being deleted is
// never newly referenced. When a resize or a delete changes the group in the
// meantime, the update starts again from what is stored, so edit may run more
// than once. edit must not call methods that take the template lock.
// Returns NotFound when the group does not exist.
//
//cloudemu:operation compute
func (m *Mock) UpdateInstanceGroupManagerGCP(_ context.Context, project, scope, name string,
	edit func(driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error)) error {
	m.templateUse.Lock()
	defer m.templateUse.Unlock()

	key := migKey(m.orDefault(project), scope, name)

	for {
		cur, ok := m.migs.Get(key)
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "instance group manager %q not found in %q", name, scope)
		}

		next, err := m.editMIG(cur, edit)
		if err != nil {
			return err
		}

		stored := false

		m.migs.Update(key, func(igm driver.GCPInstanceGroupManager) driver.GCPInstanceGroupManager {
			if !reflect.DeepEqual(igm, cur) {
				return igm
			}

			stored = true

			return next
		})

		if stored {
			return nil
		}
	}
}

// editMIG returns cur with edit's changes. Caller holds m.templateUse.
//
//nolint:gocritic // hugeParam: value struct is the natural record shape here.
func (m *Mock) editMIG(cur driver.GCPInstanceGroupManager,
	edit func(driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error)) (driver.GCPInstanceGroupManager, error) {
	cur.Spec = append(json.RawMessage(nil), cur.Spec...)

	next, err := edit(cur)
	if err != nil {
		return cur, err
	}

	if err := checkTargetSize(fieldTargetSize, next.TargetSize); err != nil {
		return cur, err
	}

	cur.TargetSize = next.TargetSize
	cur.BaseInstanceName = next.BaseInstanceName
	cur.InstanceTemplate = next.InstanceTemplate
	cur.Spec = append(json.RawMessage(nil), next.Spec...)

	return cur, m.checkTemplatesExist(&cur)
}

// ResizeInstanceGroupManagerGCP sets a MIG's targetSize (instanceGroupManagers.
// resize / setTargetSize). Returns NotFound when the group does not exist.
//
//cloudemu:operation compute
func (m *Mock) ResizeInstanceGroupManagerGCP(_ context.Context, project, zone, name string, size int) error {
	if err := checkTargetSize(fieldResizeSize, size); err != nil {
		return err
	}

	key := migKey(m.orDefault(project), zone, name)

	updated := m.migs.Update(key, func(igm driver.GCPInstanceGroupManager) driver.GCPInstanceGroupManager {
		igm.TargetSize = size
		return igm
	})

	if !updated {
		return cerrors.Newf(cerrors.NotFound, "instance group manager %q not found in zone %q", name, zone)
	}

	return nil
}
