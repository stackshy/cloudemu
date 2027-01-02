package compute

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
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

// RebuildReferences registers missing instance group names once Compute and
// Load Balancing have both loaded. An unmanaged group keeps its name and
// causes the restore to fail.
//
//cloudemu:nointercept restoring references, no operation
func (m *Mock) RebuildReferences(context.Context) error {
	if m.instanceGroups == nil {
		return nil
	}

	managers := m.migs.SortedValues()
	for i := range managers {
		igm := &managers[i]
		if m.instanceGroups.HasGCPManagedInstanceGroup(igm.Project, igm.Scope(), igm.Name) {
			continue
		}

		if err := m.instanceGroups.RegisterGCPManagedInstanceGroup(igm.Project, igm.Scope(), igm.Name); err != nil {
			return err
		}
	}

	return nil
}

// RestoreNodeGroupsGCP links pools without a saved project to their zonal
// managers. A matching name in multiple projects is ambiguous, so leave those
// managers alone. Restore runs before either service starts serving.
//
//cloudemu:nointercept restoring references, no operation
func (m *Mock) RestoreNodeGroupsGCP(pools map[string]*gkedriver.NodePool) map[string]string {
	projects := make(map[string]string)
	managers := m.migs.SortedValues()
	matches := make([]*driver.GCPInstanceGroupManager, 0, len(managers))

	for i := range managers {
		group := &managers[i]
		if !matchesNodePool(group, pools[group.Name]) {
			continue
		}

		matches = append(matches, group)

		if project, found := projects[group.Name]; found && project != group.Project {
			projects[group.Name] = ""
		} else {
			projects[group.Name] = group.Project
		}
	}

	for _, group := range matches {
		if group.NodePool || projects[group.Name] == "" {
			continue
		}

		key := migKey(group.Project, group.Zone, group.Name)
		m.migs.Update(key, func(igm driver.GCPInstanceGroupManager) driver.GCPInstanceGroupManager {
			igm.NodePool = true

			return igm
		})
	}

	return projects
}

func matchesNodePool(group *driver.GCPInstanceGroupManager, pool *gkedriver.NodePool) bool {
	return pool != nil && (group.NodePool || group.BaseInstanceName == pool.BaseInstanceName()) &&
		slices.Contains(pool.Zones(), group.Zone)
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

	return m.storeInstanceGroupManager(ctx, &igm)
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
func (m *Mock) storeInstanceGroupManager(ctx context.Context, igm *driver.GCPInstanceGroupManager) error {
	key := migKey(igm.Project, igm.Scope(), igm.Name)

	release := m.groupNames.HoldKeys(ctx, key)
	defer release()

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
// fails when an unmanaged group took it. The caller holds the key of
// the MIG in m.groupNames.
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
func (m *Mock) UpsertInstanceGroupManagerGCP(ctx context.Context, igm driver.GCPInstanceGroupManager) error {
	_, err := m.SwapNodeGroupGCP(ctx, &igm)

	return err
}

// SwapNodeGroupGCP prepares one zone and returns a rollback for the GKE call.
// The rollback applies only while the group still holds this write. It restores
// the previous group without the templates that were deleted since.
//
//cloudemu:nointercept a step of the GKE call that changes the node pool
func (m *Mock) SwapNodeGroupGCP(ctx context.Context, group *driver.GCPInstanceGroupManager) (func(), error) {
	igm := *group
	if igm.Name == "" || igm.Zone == "" {
		return func() {}, nil
	}

	igm.Project = m.orDefault(igm.Project)
	igm.Spec = slices.Clone(igm.Spec)
	igm.NodePool = true

	key := migKey(igm.Project, igm.Zone, igm.Name)

	release := m.groupNames.HoldKeys(ctx, key)
	defer release()

	if m.instanceGroups != nil {
		if err := m.instanceGroups.RegisterGCPManagedInstanceGroup(igm.Project, igm.Zone, igm.Name); err != nil {
			return nil, err
		}
	}

	if igm.CreatedAt == "" {
		igm.CreatedAt = m.opts.Clock.Now().UTC().Format(timeFormat)
	}

	// Direct Compute edits can run without the group key. Capture the previous
	// value in the same store mutation that installs the new one.
	var previous *driver.GCPInstanceGroupManager

	found, err := m.migs.Mutate(key, func(current *driver.GCPInstanceGroupManager) error {
		if !current.NodePool {
			return errManagerTaken(&igm)
		}

		old := *current
		previous = &old
		igm.CreatedAt = cmp.Or(old.CreatedAt, igm.CreatedAt)
		*current = igm

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		m.migs.Set(key, igm)
	}

	return func() { m.undoNodeGroup(ctx, &igm, previous) }, nil
}

func (m *Mock) undoNodeGroup(ctx context.Context, written, previous *driver.GCPInstanceGroupManager) {
	key := migKey(written.Project, written.Zone, written.Name)

	release := m.groupNames.HoldKeys(ctx, key)
	defer release()

	// The instance group is another service: call it after templateUse is free.
	if m.restoreNodeGroup(key, written, previous) {
		m.setInstanceGroup(written.Project, written.Zone, written.Name, false)
	}
}

// restoreNodeGroup puts previous back while the group at key still holds
// written. It reports whether the write had created the group and removed it.
// Caller holds the group key.
func (m *Mock) restoreNodeGroup(key string, written, previous *driver.GCPInstanceGroupManager) bool {
	// A template the write left unused may be gone. The lock keeps the others
	// from being deleted until the group names them again.
	m.templateUse.Lock()
	defer m.templateUse.Unlock()

	var restored driver.GCPInstanceGroupManager
	if previous != nil {
		restored = *previous
		m.dropMissingTemplates(&restored)
	}

	var removed bool

	m.migs.UpdateOrDelete(key, func(current driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, bool) {
		if !current.NodePool || !reflect.DeepEqual(current, *written) {
			return current, true
		}

		if previous != nil {
			return restored, true
		}

		removed = true

		return current, false
	})

	return removed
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

// HasNodeGroupGCP reports whether a MIG a node pool made is stored, for the
// instanceGroupUrls of a GKE answer. An empty project is the default project.
//
//cloudemu:nointercept a read for the GKE answer; no Compute Engine operation
func (m *Mock) HasNodeGroupGCP(project, zone, name string) bool {
	igm, ok := m.migs.Get(migKey(m.orDefault(project), zone, name))

	return ok && igm.NodePool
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

// DeleteNodeGroupGCP removes a node pool's MIG and its instance group even when
// a backend service uses it, as GKE does with the groups of a deleted pool. A
// missing group or a group created outside GKE is a no-op.
//
//cloudemu:nointercept a step of the GKE call that changes the node pool; no Compute Engine operation
func (m *Mock) DeleteNodeGroupGCP(ctx context.Context, project, zone, name string) error {
	project = m.orDefault(project)

	key := migKey(project, zone, name)

	release := m.groupNames.HoldKeys(ctx, key)
	defer release()

	// Only the caller that removed the MIG frees its name: a create for the same
	// name may hold the claim now.
	if group, ok := m.migs.Get(key); ok && group.NodePool && m.migs.Delete(key) {
		m.setInstanceGroup(project, zone, name, false)
	}

	return nil
}

// DeleteInstanceGroupManagerGCP removes a MIG and its instance group
// (instanceGroupManagers.delete). It returns NotFound when there is no such MIG
// and FailedPrecondition when a backend service uses its instance group.
//
//cloudemu:operation compute
func (m *Mock) DeleteInstanceGroupManagerGCP(ctx context.Context, project, location, name string) error {
	project = m.orDefault(project)
	key := migKey(project, location, name)
	missing := cerrors.Newf(cerrors.NotFound, "The resource 'instanceGroupManagers/%s' was not found", name)

	release := m.groupNames.HoldKeys(ctx, key)
	defer release()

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
// names exist. The check and the store run under the template lock, so a template
// being deleted is never newly referenced; edit runs with no lock held. When a
// resize or a delete changes the group in the meantime, the update starts again
// from what is stored, so edit may run more than once.
// Returns NotFound when the group does not exist.
//
//cloudemu:operation compute
func (m *Mock) UpdateInstanceGroupManagerGCP(_ context.Context, project, scope, name string,
	edit func(driver.GCPInstanceGroupManager) (driver.GCPInstanceGroupManager, error)) error {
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

		stored, err := m.storeEdit(key, &cur, &next)
		if err != nil || stored {
			return err
		}
	}
}

// storeEdit stores next if its templates exist and the MIG is still cur, and
// reports whether it did.
func (m *Mock) storeEdit(key string, cur, next *driver.GCPInstanceGroupManager) (bool, error) {
	m.templateUse.Lock()
	defer m.templateUse.Unlock()

	var (
		stored bool
		err    error
	)

	m.migs.Update(key, func(igm driver.GCPInstanceGroupManager) driver.GCPInstanceGroupManager {
		if !reflect.DeepEqual(igm, *cur) {
			return igm
		}

		// A concurrent edit may have replaced and released the old template.
		if err = m.checkTemplatesExist(next); err != nil {
			return igm
		}

		stored = true

		return *next
	})

	return stored, err
}

// editMIG returns cur with edit's changes.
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

	return cur, nil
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
