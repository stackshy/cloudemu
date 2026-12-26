package loadbalancer

// The names of instance groups, managed and unmanaged, and the backend services
// that use them. Mock.groupMu covers each check together with its write, so two
// groups never share a name and no backend service keeps a deleted group.

import (
	"context"
	"encoding/json"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

var (
	_ driver.GCPManagedInstanceGroups    = (*Mock)(nil)
	_ driver.GCPInstanceGroupMemberStore = (*Mock)(nil)
	_ driver.GCPBackendGroupChecker      = (*Mock)(nil)
)

// The nouns errors use for a group.
const (
	nounInstanceGroup        = "instance_group"
	nounInstanceGroupManager = "instance_group_manager"
	nounNEG                  = "network_endpoint_group"
)

// managedGroup is the instance group of a managed instance group. Retiring is set
// while its manager is being deleted.
type managedGroup struct {
	Retiring bool `json:"retiring,omitempty"`
}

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
func (m *Mock) ClaimGCPManagedInstanceGroup(project, scope, name string) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	// An unmanaged regional group can be stored under either collection.
	unmanaged := m.gcpResources.Has(gcpResourceKey(project, collInstanceGroups, scope, name)) ||
		m.gcpResources.Has(gcpResourceKey(project, collRegionGroups, scope, name))

	if unmanaged || !m.managedGroups.SetIfAbsent(managedGroupKey(project, scope, name), managedGroup{}) {
		return groupExists(project, collInstanceGroups, scope, name)
	}

	return nil
}

// RetireGCPManagedInstanceGroup starts the delete of a managed instance group.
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

// SetGCPManagedInstanceGroup records that a managed instance group exists or is
// gone.
func (m *Mock) SetGCPManagedInstanceGroup(project, scope, name string, exists bool) {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	key := managedGroupKey(project, scope, name)
	if exists {
		m.managedGroups.Set(key, managedGroup{})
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

// UpdateGCPInstanceGroupMembers applies mutate to an unmanaged instance group.
func (m *Mock) UpdateGCPInstanceGroupMembers(
	ctx context.Context, collection, scope, name string, regional bool, mutate func(*driver.GCPResource),
) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	if _, managed := m.findManagedGroup(m.project(ctx), scope, name, regional); managed {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Cannot modify instances in instance group '%s' because it is managed by an instance group manager.", name)
	}

	return m.UpdateGCPResource(ctx, collection, scope, name, mutate)
}

// findManagedGroup returns the managed group of a zone, or of a region when
// regional is set. The caller holds groupMu.
func (m *Mock) findManagedGroup(project, scope, name string, regional bool) (managedGroup, bool) {
	g, ok := m.managedGroups.Get(managedGroupKey(project, scope, name))

	return g, ok && zoneName.MatchString(scope) != regional
}

// CheckGCPBackendGroup checks the group of one backend of a backend service.
func (m *Mock) CheckGCPBackendGroup(ctx context.Context, index int, group string) error {
	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	return m.checkBackendGroup(ctx, index, group)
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
	collection, scope, name := driver.ParseGCPBackendGroup(ref)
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
	if owner := projectctx.FromPath(ref); owner != "" && owner != project {
		return false
	}

	if m.gcpResources.Has(gcpResourceKey(project, collection, scope, name)) {
		return true
	}

	g, ok := m.findManagedGroup(project, scope, name, collection == collRegionGroups)

	return ok && !g.Retiring && isInstanceGroup(collection)
}

// backendServiceUsing returns the name of a backend service of project whose
// backends include the group, or "" when none does. The scope must match too: a
// group of the same name in another zone is another group.
func (m *Mock) backendServiceUsing(project, collection, scope, name string) string {
	tgs := m.tgs.All()
	for arn := range tgs {
		if projectctx.FromPath(arn) != project {
			continue
		}

		for _, ref := range backendGroups(tgs[arn].Tags) {
			if c, s, n := driver.ParseGCPBackendGroup(ref); c != collection || s != scope || n != name {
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

func groupExists(project, collection, scope, name string) error {
	kind := "regions"
	if zoneName.MatchString(scope) {
		kind = "zones"
	}

	return cerrors.Newf(cerrors.AlreadyExists, "The resource 'projects/%s/%s/%s/%s/%s' already exists",
		project, kind, scope, collection, name)
}

func groupInUse(noun, name, user string) error {
	return cerrors.Newf(cerrors.FailedPrecondition, "The %s resource '%s' is already being used by '%s'", noun, name, user)
}
