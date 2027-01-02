package loadbalancer

// The names of instance groups, managed and unmanaged, and the backend services
// that use them. Mock.groupMu covers each check together with its write, so two
// groups never share a name and no backend service keeps a deleted group.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	pkgscope "github.com/stackshy/cloudemu/v2/services/scope"
)

// The nouns errors use for a group.
const (
	nounInstanceGroup        = "instance_group"
	nounInstanceGroupManager = "instance_group_manager"
	nounNEG                  = "network_endpoint_group"
)

// managedGroup is the instance group of a managed instance group. Pending is set
// until its manager is stored, and Retiring while its manager is being deleted.
// No backend service can use either.
type managedGroup struct {
	Pending  bool `json:"pending,omitempty"`
	Retiring bool `json:"retiring,omitempty"`
}

func (g managedGroup) usable() bool { return !g.Pending && !g.Retiring }

func managedGroupKey(project, scope, name string) string {
	return project + keySep + scope + keySep + name
}

func isInstanceGroup(collection string) bool {
	return collection == collInstanceGroups || collection == collRegionGroups
}

func isBackendGroup(collection string) bool {
	return isInstanceGroup(collection) || collection == collNEGs
}

// ClaimGCPManagedInstanceGroup takes the name of a new managed instance group.
//
//cloudemu:nointercept a step of the Compute Engine call on the managed instance group
func (m *Mock) ClaimGCPManagedInstanceGroup(project, scope, name string) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	if m.hasUnmanagedGroup(project, scope, name) ||
		!m.managedGroups.SetIfAbsent(managedGroupKey(project, scope, name), managedGroup{Pending: true}) {
		return groupExists(project, collInstanceGroups, scope, name)
	}

	return nil
}

// hasUnmanagedGroup reports whether an unmanaged group has the name. A regional
// one can be stored under either collection. The caller holds groupMu.
func (m *Mock) hasUnmanagedGroup(project, scope, name string) bool {
	return m.gcpResources.Has(gcpResourceKey(project, collInstanceGroups, scope, name)) ||
		m.gcpResources.Has(gcpResourceKey(project, collRegionGroups, scope, name))
}

// RegisterGCPManagedInstanceGroup records a managed instance group without a
// claim first. A group being deleted stays retiring and is refused with Aborted.
//
//cloudemu:nointercept a step of the GKE or Compute Engine call that stores the manager
func (m *Mock) RegisterGCPManagedInstanceGroup(project, scope, name string) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	if m.hasUnmanagedGroup(project, scope, name) {
		return groupExists(project, collInstanceGroups, scope, name)
	}

	key := managedGroupKey(project, scope, name)
	if g, ok := m.managedGroups.Get(key); ok && g.Retiring {
		return cerrors.Newf(cerrors.Aborted, "The resource 'instanceGroupManagers/%s' is being deleted", name)
	}

	m.managedGroups.Set(key, managedGroup{})

	return nil
}

// HasGCPManagedInstanceGroup reports whether the name is taken for a managed
// instance group.
//
//cloudemu:nointercept a check of a restore, no operation
func (m *Mock) HasGCPManagedInstanceGroup(project, scope, name string) bool {
	return m.managedGroups.Has(managedGroupKey(project, scope, name))
}

// RetireGCPManagedInstanceGroup starts the delete of a managed instance group.
//
//cloudemu:nointercept a step of the Compute Engine call on the managed instance group
func (m *Mock) RetireGCPManagedInstanceGroup(project, scope, name string) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	key := managedGroupKey(project, scope, name)
	if g, ok := m.managedGroups.Get(key); !ok || g.Retiring {
		return cerrors.Newf(cerrors.NotFound, "The resource 'instanceGroupManagers/%s' was not found", name)
	}

	collection := collRegionGroups
	if zoneName.MatchString(scope) {
		collection = collInstanceGroups
	}

	if user := m.backendServiceUsing(project, collection, scope, name); user != "" {
		return groupInUse(nounInstanceGroupManager, name, user)
	}

	m.managedGroups.Set(key, managedGroup{Retiring: true})

	return nil
}

// SetGCPManagedInstanceGroup makes a claimed managed instance group usable, or
// frees its name.
//
//cloudemu:nointercept a step of the Compute Engine call on the managed instance group
func (m *Mock) SetGCPManagedInstanceGroup(project, scope, name string, exists bool) {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	key := managedGroupKey(project, scope, name)
	if exists {
		// A delete that started meanwhile keeps the group retiring.
		if g, ok := m.managedGroups.Get(key); ok && g.Pending && !g.Retiring {
			m.managedGroups.Set(key, managedGroup{})
		}

		return
	}

	m.managedGroups.Delete(key)
}

// checkGroupDelete rejects the delete of a group that is managed or that a
// backend service uses. The caller holds groupMu.
func (m *Mock) checkGroupDelete(project, collection, scope, name string) error {
	noun := nounNEG

	if isInstanceGroup(collection) {
		noun = nounInstanceGroup

		if m.managedGroups.Has(managedGroupKey(project, scope, name)) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"The instance group '%s' is managed by an instance group manager and cannot be deleted directly.", name)
		}
	}

	if user := m.backendServiceUsing(project, collection, scope, name); user != "" {
		return groupInUse(noun, name, user)
	}

	return nil
}

// checkManagedMembers refuses a change of the instances of a managed instance
// group: its manager owns them. The caller found no stored group to change.
func (m *Mock) checkManagedMembers(ctx context.Context, collection, scope, name string, mutate func(*driver.GCPResource)) error {
	if !isInstanceGroup(collection) || !m.managedGroups.Has(managedGroupKey(m.project(ctx), scope, name)) {
		return nil
	}

	// mutate gets the group as it reads, and nothing it changes is stored.
	probe, ok := m.managedInstanceGroup(ctx, m.project(ctx), collection, scope, name)
	if !ok {
		return nil
	}

	// The group is read first: no call to Compute Engine is made under the lock.
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	mutate(probe)

	if _, members := probe.Body[driver.GCPInstanceGroupMembersKey]; !members {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Cannot modify instances in instance group '%s' because it is managed by an instance group manager.", name)
}

// GetGCPGroupHealth returns the HEALTHY entries of a group. The instances of a
// managed group with a size are not listed here, so it counts as one entry.
//
//cloudemu:name GetGCPResource
func (m *Mock) GetGCPGroupHealth(ctx context.Context, ref string) ([]string, error) {
	collection, location, name := driver.ParseGCPGroupRef(ref)
	if owner := pkgscope.FromPath(ref); !isInstanceGroup(collection) || owner != "" && owner != m.project(ctx) {
		return []string{ref}, nil
	}

	res, err := m.GetGCPResource(ctx, collection, location, name)
	if cerrors.IsNotFound(err) {
		return []string{ref}, nil
	}

	if err != nil {
		return nil, err
	}

	members := instanceGroupMembers(res.Body)
	if size, managed := res.Body[driver.GCPManagedInstanceSizeKey].(int); managed && size > 0 && len(members) == 0 {
		return []string{ref}, nil
	}

	return members, nil
}

// instanceGroupMembers returns the members stored in a group body, sorted. A
// restored body holds them as []any.
func instanceGroupMembers(body map[string]any) []string {
	var out []string

	switch v := body[driver.GCPInstanceGroupMembersKey].(type) {
	case []string:
		out = slices.Clone(v)
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}

	slices.Sort(out)

	return out
}

// InstanceGroupManagerReader reads the managed instance groups Compute Engine
// holds.
type InstanceGroupManagerReader interface {
	GetInstanceGroupManagerGCP(ctx context.Context, project, scope, name string) (*computedriver.GCPInstanceGroupManager, error)
}

// SetInstanceGroupManagers wires the compute service, which the instance group of
// a managed instance group is read from.
func (m *Mock) SetInstanceGroupManagers(migs InstanceGroupManagerReader) {
	m.migs = migs
}

// managedInstanceGroup returns the instance group of a managed instance group, as
// its manager is now.
func (m *Mock) managedInstanceGroup(ctx context.Context, project, collection, scope, name string) (*driver.GCPResource, bool) {
	// Regional groups can also be read through instanceGroups.
	if collection == collRegionGroups && zoneName.MatchString(scope) {
		return nil, false
	}

	g, ok := m.managedGroups.Get(managedGroupKey(project, scope, name))
	if !ok || !g.usable() || m.migs == nil {
		return nil, false
	}

	igm, err := m.migs.GetInstanceGroupManagerGCP(ctx, project, scope, name)
	if err != nil {
		return nil, false
	}

	body := map[string]any{
		fieldName:                        igm.Name,
		"size":                           igm.TargetSize,
		driver.GCPManagedInstanceSizeKey: igm.TargetSize,
	}

	var spec struct {
		NamedPorts []any `json:"namedPorts"`
	}

	if json.Unmarshal(igm.Spec, &spec) == nil && len(spec.NamedPorts) > 0 {
		body["namedPorts"] = spec.NamedPorts
	}

	return &driver.GCPResource{
		Collection: collInstanceGroups, Scope: scope, Name: name, ID: idgen.GCPNumericID(scope + "/" + name),
		CreationTimestamp: igm.CreatedAt, Body: body,
	}, true
}

// listManagedInstanceGroups returns the instance groups of the managed instance
// groups of a scope. Without a scope, as an aggregated list asks, the zonal ones
// are in instanceGroups and the regional ones in regionInstanceGroups.
func (m *Mock) listManagedInstanceGroups(ctx context.Context, collection, scope string) []driver.GCPResource {
	if !isInstanceGroup(collection) {
		return nil
	}

	var out []driver.GCPResource

	for _, key := range m.managedGroups.Keys() {
		parts := strings.Split(key, keySep)
		project, at, name := parts[0], parts[1], parts[2]
		wanted := at == scope || scope == "" && zoneName.MatchString(at) == (collection == collInstanceGroups)

		if !wanted || !m.inProject(ctx, project) {
			continue
		}

		if res, ok := m.managedInstanceGroup(ctx, project, collection, at, name); ok {
			out = append(out, *res)
		}
	}

	return out
}

// findManagedGroup returns the managed group of a zone, or of a region when
// regional is set.
func (m *Mock) findManagedGroup(project, scope, name string, regional bool) (managedGroup, bool) {
	g, ok := m.managedGroups.Get(managedGroupKey(project, scope, name))

	return g, ok && zoneName.MatchString(scope) != regional
}

// checkBackendGroups rejects backend service tags whose backends name a group that
// does not exist in the request's project. The caller holds groupMu.
func (m *Mock) checkBackendGroups(ctx context.Context, tags map[string]string) error {
	for i, ref := range backendGroups(tags) {
		if err := m.checkBackendGroup(ctx, i, ref); err != nil {
			return err
		}
	}

	return nil
}

// checkBackendGroup rejects the group of the backend at index when it does not
// exist in the request's project. The caller holds groupMu.
func (m *Mock) checkBackendGroup(ctx context.Context, index int, ref string) error {
	collection, scope, name := driver.ParseGCPGroupRef(ref)
	if collection == "" || m.backendGroupExists(m.project(ctx), ref, collection, scope, name) {
		return nil
	}

	noun := nounInstanceGroup
	if collection == collNEGs {
		noun = nounNEG
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid value for field 'resource.backends[%d].group': '%s'. The referenced %s resource cannot be found.", index, ref, noun)
}

func (m *Mock) backendGroupExists(project, ref, collection, scope, name string) bool {
	if owner := pkgscope.FromPath(ref); owner != "" && owner != project {
		return false
	}

	if m.gcpResources.Has(gcpResourceKey(project, collection, scope, name)) {
		return true
	}

	g, ok := m.findManagedGroup(project, scope, name, collection == collRegionGroups)

	return ok && g.usable() && isInstanceGroup(collection)
}

// backendServiceUsing returns the name of a backend service of project whose
// backends include the group, or "" when none does. The scope must match too: a
// group of the same name in another zone is another group.
func (m *Mock) backendServiceUsing(project, collection, scope, name string) string {
	tgs := m.tgs.All()
	for arn := range tgs {
		if pkgscope.FromPath(arn) != project {
			continue
		}

		for _, ref := range backendGroups(tgs[arn].Tags) {
			if c, s, n := driver.ParseGCPGroupRef(ref); c != collection || s != scope || n != name {
				continue
			}

			if user := tgs[arn].Tags[driver.GCPBackendServiceNameTag]; user != "" {
				return user
			}

			return tgs[arn].Name
		}
	}

	return ""
}

// backendGroups returns the group reference of each backend in a backend
// service's tags.
func backendGroups(tags map[string]string) []string {
	var backends []struct {
		Group string `json:"group"`
	}

	if json.Unmarshal([]byte(tags[driver.GCPBackendServiceBackendsTag]), &backends) != nil {
		return nil
	}

	out := make([]string, len(backends))
	for i := range backends {
		out[i] = backends[i].Group
	}

	return out
}

// The scope segments of a resource path.
const (
	kindRegions = "regions"
	kindZones   = "zones"
)

func groupExists(project, collection, scope, name string) error {
	kind := kindRegions
	if zoneName.MatchString(scope) {
		kind = kindZones
	}

	return cerrors.Newf(cerrors.AlreadyExists, "The resource 'projects/%s/%s/%s/%s/%s' already exists",
		project, kind, scope, collection, name)
}

func groupInUse(noun, name, user string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, reasonResourceInUse,
		"The %s resource '%s' is already being used by '%s'", noun, name, user)
}
