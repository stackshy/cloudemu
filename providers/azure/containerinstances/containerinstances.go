// Package containerinstances provides an in-memory mock of Azure Container
// Instances (Microsoft.ContainerInstance/containerGroups). When a
// config.ContainerEngine is wired it runs the group's containers for real via
// the shared containerengine helper, mirroring how providers/aws/ecs backs its
// tasks, and reflects the engine's observed states and exit codes into the
// group's instanceView. With no engine configured it stays fully synthetic.
package containerinstances

import (
	"cmp"
	"context"
	"maps"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/container/containerengine"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock implements driver.ContainerInstances.
var _ driver.ContainerInstances = (*Mock)(nil)

const (
	// ACI restart policies. Never runs the containers to completion once;
	// OnFailure re-runs them while a container exits non-zero; Always (the ACI
	// default) hosts a long-running workload that is restarted regardless of exit.
	restartPolicyNever     = "Never"
	restartPolicyOnFailure = "OnFailure"
	restartPolicyAlways    = "Always"

	// maxOnFailureRestarts bounds the OnFailure restart loop so a container that
	// always fails cannot loop forever in the emulator.
	maxOnFailureRestarts = 5

	provisioningStateSucceeded = "Succeeded"

	// Group-level instanceView states.
	groupStateRunning   = "Running"
	groupStateSucceeded = "Succeeded"
	groupStateFailed    = "Failed"
	groupStateStopped   = "Stopped"

	// Per-container instanceView.currentState states (ACI vocabulary).
	containerStateRunning    = "Running"
	containerStateTerminated = "Terminated"

	// Engine container states surfaced by config.ContainerEngine.
	engineStateRunning = "running"
	engineStateExited  = "exited"
)

// groupData is a stored container group plus its engine linkage.
type groupData struct {
	group  driver.ContainerGroup
	handle string // config.ContainerEngine handle; empty when not engine-backed
	// engineBacked marks a group whose containers were run on a
	// config.ContainerEngine, so logs and teardown route to the engine.
	engineBacked bool
}

// Mock is an in-memory Azure Container Instances implementation.
type Mock struct {
	containers.Reporter

	groups *memstore.Store[*groupData]
	opts   *config.Options
	mu     sync.Mutex // guards the read and write back of a stored group

	// engineOps holds a group while a container engine starts or stops its
	// containers, so no engine call runs under mu.
	engineOps idempotency.Keys

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Azure Container Instances mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes: writes,
		groups: memstore.New[*groupData](counted),
		opts:   opts,
	}
}

// groupKey builds the composite key container groups are stored under. A
// container group's ARM identity is {subscription, resourceGroup, name}: see
// the CreateOrUpdate URI parameters at
// https://learn.microsoft.com/en-us/rest/api/container-instances/container-groups/create-or-update
// (subscriptionId, resourceGroupName, and containerGroupName are all required
// path segments), so a group named "cg1" in one resource group must never
// collide with (or be overwritten/leaked to) a same-named group in another
// resource group or subscription.
func groupKey(subscription, resourceGroup, name string) string {
	return subscription + "/" + resourceGroup + "/" + name
}

// CreateContainerGroup creates the group, replacing any existing group of the
// same name within the same subscription/resource group (ARM PUT is
// create-or-update). When an engine is wired the containers run for real and
// their observed state is reflected back.
//
//nolint:gocritic // cfg is the by-value config defined by the driver interface.
func (m *Mock) CreateContainerGroup(ctx context.Context, cfg driver.ContainerGroupConfig) (*driver.ContainerGroup, error) {
	cfg.Location = cmp.Or(cfg.Location, defaultLocation)
	key := groupKey(cfg.Scope.Subscription, cfg.Scope.ResourceGroup, cfg.Name)

	release := m.engineOps.HoldKeys(ctx, key)
	defer release()

	// Replacing an existing group tears down its prior engine workload first.
	if prev, ok := m.groups.Get(key); ok {
		m.stopWorkload(ctx, prev)
	}

	group := driver.ContainerGroup{
		Name:              cfg.Name,
		Location:          cfg.Location,
		OSType:            cfg.OSType,
		RestartPolicy:     cfg.RestartPolicy,
		ProvisioningState: provisioningStateSucceeded,
		State:             groupStateRunning,
		Containers:        synthContainers(cfg.Containers),
		IPAddress:         assignIPAddress(cfg.IPAddress, cfg.Location),
		Tags:              cfg.Tags,
		Scope:             cfg.Scope,
	}

	data := &groupData{group: group}
	if err := m.backWithEngine(ctx, &cfg, data); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.groups.Set(key, data)
	m.mu.Unlock()

	out := data.group

	return &out, nil
}

// backWithEngine runs the group's containers on the configured ContainerEngine
// (when one is wired) and reflects the observed per-container state and group
// state back onto data. It is a no-op when no engine is configured, leaving the
// synthetic Running state in place.
func (m *Mock) backWithEngine(ctx context.Context, cfg *driver.ContainerGroupConfig, data *groupData) error {
	policy := effectiveRestartPolicy(cfg.RestartPolicy)

	spec := config.ContainerRunSpec{
		Name:       cfg.Name,
		Containers: engineContainers(cfg.Containers),
		// Never and OnFailure run to completion so exit codes are observed (and,
		// for OnFailure, drive restarts); Always hosts a long-running workload, so
		// it stays detached and never blocks on an exit that may not come.
		RunToCompletion: policy != restartPolicyAlways,
	}

	handle, statuses, err := containerengine.Run(ctx, m.opts.ContainerEngine, spec)
	if err != nil {
		return cerrors.Newf(cerrors.Internal, "run container group %q: %v", cfg.Name, err)
	}

	if handle == "" {
		return nil
	}

	if policy == restartPolicyOnFailure {
		handle, statuses, err = m.restartOnFailure(ctx, spec, handle, statuses)
		if err != nil {
			return cerrors.Newf(cerrors.Internal, "run container group %q: %v", cfg.Name, err)
		}
	}

	data.handle = handle
	data.engineBacked = true
	applyStatuses(&data.group, statuses, m.opts.Clock.Now())
	adjustGroupState(&data.group, policy, statuses)

	return nil
}

// restartOnFailure re-runs the workload while any container exited non-zero, up
// to maxOnFailureRestarts. Each retry tears down the previous run first so no
// container leaks; the handle and statuses of the final run are returned.
func (m *Mock) restartOnFailure(
	ctx context.Context, spec config.ContainerRunSpec, handle string, statuses []config.ContainerStatus,
) (string, []config.ContainerStatus, error) {
	for attempt := 0; attempt < maxOnFailureRestarts && anyNonZeroExit(statuses); attempt++ {
		_ = containerengine.Stop(ctx, m.opts.ContainerEngine, handle)

		h, s, err := containerengine.Run(ctx, m.opts.ContainerEngine, spec)
		if err != nil {
			return handle, statuses, err
		}

		handle, statuses = h, s
	}

	return handle, statuses, nil
}

// UpdateContainerGroupTags updates an existing group's tags and returns it,
// leaving the running workload untouched. Nil tags keep the stored set, an
// empty non-nil map clears it, and non-empty tags merge into it.
func (m *Mock) UpdateContainerGroupTags(
	_ context.Context, subscription, resourceGroup, name string, tags map[string]string,
) (*driver.ContainerGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := groupKey(subscription, resourceGroup, name)

	stored, ok := m.groups.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container group %q not found", name)
	}

	data := stored.Clone()

	var nextTags map[string]string

	switch {
	case tags == nil:
		nextTags = data.group.Tags
	case len(tags) == 0:
		nextTags = map[string]string{}
	default:
		nextTags = make(map[string]string, len(data.group.Tags)+len(tags))
		maps.Copy(nextTags, data.group.Tags)
		maps.Copy(nextTags, tags)
	}

	// A stored group is never changed in place: readers may hold it.
	next := *data
	next.group.Tags = nextTags

	m.groups.Set(key, &next)

	out := next.group

	return &out, nil
}

// GetContainerGroup returns the recorded group scoped to subscription and
// resourceGroup.
func (m *Mock) GetContainerGroup(_ context.Context, subscription, resourceGroup, name string) (*driver.ContainerGroup, error) {
	data, ok := m.groups.Get(groupKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container group %q not found", name)
	}

	out := data.group

	return &out, nil
}

// DeleteContainerGroup removes the group scoped to subscription and
// resourceGroup, tearing down any engine workload.
func (m *Mock) DeleteContainerGroup(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.ContainerInstance/containerGroups", name)

	if !m.removeGroup(ctx, groupKey(subscription, resourceGroup, name)) {
		return cerrors.Newf(cerrors.NotFound, "container group %q not found", name)
	}

	return nil
}

// removeGroup tears down a group's engine workload, then removes the group. It
// reports whether the group existed.
func (m *Mock) removeGroup(ctx context.Context, key string) bool {
	release := m.engineOps.HoldKeys(ctx, key)
	defer release()

	data, ok := m.groups.Get(key)
	if !ok {
		return false
	}

	m.stopWorkload(ctx, data)

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.groups.Delete(key)
}

// Purge deletes every container group recorded under the given
// subscription and resource group, tearing down any engine workload. It backs
// the ARM resource-group delete cascade. An unscoped group (created through
// the portable API) is never selected.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for key, data := range m.groups.All() {
		if data.group.Scope.InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.removeGroup(ctx, key)
		}
	}

	return nil
}

// ListContainerGroups returns the groups visible under filter: a zero filter
// lists every group in the store (subscription-wide when only Subscription is
// set, matching the ARM ListByResourceGroup/List distinction).
func (m *Mock) ListContainerGroups(_ context.Context, filter scope.Scope) ([]driver.ContainerGroup, error) {
	stored := m.groups.SortedValues()
	out := make([]driver.ContainerGroup, 0, len(stored))

	for _, data := range stored {
		if data.group.Scope.Matches(filter) {
			out = append(out, data.group)
		}
	}

	return out, nil
}

// ContainerLogs returns the engine-captured output for one container in the
// group scoped to subscription and resourceGroup. It is empty for a group
// that never ran on an engine, and NotFound when the group has no such container.
func (m *Mock) ContainerLogs(ctx context.Context, subscription, resourceGroup, group, container string, tail int) (string, error) {
	data, ok := m.groups.Get(groupKey(subscription, resourceGroup, group))
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "container group %q not found", group)
	}

	if !containerExists(&data.group, container) {
		return "", cerrors.Newf(cerrors.NotFound, "container %q not found in group %q", container, group)
	}

	if !data.engineBacked {
		return "", nil
	}

	return containerengine.Logs(ctx, m.opts.ContainerEngine, data.handle, container, tail)
}

// stopWorkload tears down an engine-backed group's containers. It is a no-op for
// a synthetic group.
func (m *Mock) stopWorkload(ctx context.Context, data *groupData) {
	if !data.engineBacked {
		return
	}

	_ = containerengine.Stop(ctx, m.opts.ContainerEngine, data.handle)
}
