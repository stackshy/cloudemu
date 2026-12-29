package virtualmachines

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Per-instance power states a materialized scale-set VM reports. They mirror
// the ARM PowerState codes the wire layer echoes, so the server can render them
// directly without a translation table.
const (
	scaleSetVMRunning     = "running"
	scaleSetVMStopped     = "stopped"
	scaleSetVMDeallocated = "deallocated"
)

// CreateScaleSet stores a VMSS, defaulting the fields real Azure fills in.
//
//nolint:gocritic // hugeParam: s mirrors the driver.ScaleSets interface signature.
func (m *Mock) CreateScaleSet(_ context.Context, s driver.ScaleSet) (*driver.ScaleSet, error) {
	if s.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "scale set name is required")
	}

	m.applyScaleSetDefaults(&s)

	// CreateOrUpdate is idempotent: on a re-PUT of an existing scale set, carry
	// its already-materialized instances forward so their power state survives,
	// then reconcile only the count to the requested capacity.
	key := scaleSetKey(s.Subscription, s.ResourceGroup, s.Name)
	if existing, ok := m.scaleSets.Get(key); ok {
		s.Instances = existing.Instances
	}

	s.Instances = reconcileScaleSetVMs(s.Instances, s.Capacity)

	stored := s

	m.scaleSets.Set(key, &stored)

	out := stored

	return &out, nil
}

// applyScaleSetDefaults fills the fields real Azure defaults on create, in
// place. A zero capacity is defaulted to 1 only when it wasn't explicitly
// requested; an explicit "capacity":0 (scale-in-to-zero) is honored: a VMSS at
// capacity 0 is a valid, running-with-no-instances state.
func (m *Mock) applyScaleSetDefaults(s *driver.ScaleSet) {
	if s.ID == "" {
		s.ID = fmt.Sprintf(
			"/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Compute/virtualMachineScaleSets/%s", s.Name)
	}

	if s.Location == "" {
		s.Location = cmp.Or(m.opts.Region, defaultLocation)
	}

	if s.SKUName == "" {
		s.SKUName = "Standard_D2s_v3"
	}

	if s.SKUTier == "" {
		s.SKUTier = "Standard"
	}

	if s.Capacity == 0 && !s.CapacityZero {
		s.Capacity = 1
	}

	if s.Priority == "" {
		s.Priority = "Regular"
	}

	if s.OSType == "" {
		s.OSType = "Linux"
	}
}

// reconcileScaleSetVMs returns the instance set a scale set at capacity should
// hold, given the instances it currently holds. It always returns a fresh
// slice (never aliasing existing) so the caller can store it without sharing a
// backing array with a prior version. Scaling out appends new instances with
// the next monotonic ordinals (so a gap left by a deleted instance is not
// reused); scaling in drops the highest-ordinal instances, matching Azure's
// default scale-in ordering.
func reconcileScaleSetVMs(existing []driver.ScaleSetVM, capacity int) []driver.ScaleSetVM {
	if capacity < 0 {
		capacity = 0
	}

	out := make([]driver.ScaleSetVM, len(existing))
	copy(out, existing)
	sortScaleSetVMs(out)

	if len(out) > capacity {
		return out[:capacity]
	}

	for next := nextOrdinal(out); len(out) < capacity; next++ {
		out = append(out, driver.ScaleSetVM{
			InstanceID:        strconv.Itoa(next),
			ProvisioningState: "Succeeded",
			PowerState:        scaleSetVMRunning,
		})
	}

	return out
}

// sortScaleSetVMs orders instances by numeric ordinal ascending; a non-numeric
// id (never produced by us) sorts after the numeric ones by string.
func sortScaleSetVMs(vms []driver.ScaleSetVM) {
	sort.SliceStable(vms, func(i, j int) bool {
		a, aok := ordinalOf(vms[i].InstanceID)
		b, bok := ordinalOf(vms[j].InstanceID)

		if aok && bok {
			return a < b
		}

		if aok != bok {
			return aok
		}

		return vms[i].InstanceID < vms[j].InstanceID
	})
}

// nextOrdinal returns the smallest ordinal not already in use, one past the
// highest numeric instanceId, or 0 when there are none.
func nextOrdinal(vms []driver.ScaleSetVM) int {
	next := 0

	for i := range vms {
		if n, ok := ordinalOf(vms[i].InstanceID); ok && n >= next {
			next = n + 1
		}
	}

	return next
}

func ordinalOf(id string) (int, bool) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return 0, false
	}

	return n, true
}

// scaleSetKey is the store key of a scale set. Scale set names are unique per
// resource group (and case-insensitive), so the same name in two resource
// groups is two scale sets.
func scaleSetKey(subscription, resourceGroup, name string) string {
	return strings.ToLower(subscription + "/" + resourceGroup + "/" + name)
}

// findScaleSetKey resolves a scale set to its store key, matching names
// case-insensitively. An empty subscription or resource group matches any, for
// callers that address a scale set by name alone; the first match in key
// order wins.
func (m *Mock) findScaleSetKey(subscription, resourceGroup, name string) (string, bool) {
	keys := m.scaleSets.Keys()
	slices.Sort(keys)

	for _, key := range keys {
		s, ok := m.scaleSets.Get(key)
		if ok && strings.EqualFold(s.Name, name) && matchesOrAny(s.Subscription, subscription) &&
			matchesOrAny(s.ResourceGroup, resourceGroup) {
			return key, true
		}
	}

	return "", false
}

func matchesOrAny(recorded, want string) bool {
	return want == "" || strings.EqualFold(recorded, want)
}

// ListScaleSetVMs returns the materialized VMs of a scale set (ARM VMSS VMs
// List). Returns NotFound when no scale set with that name exists.
func (m *Mock) ListScaleSetVMs(_ context.Context, subscription, resourceGroup, vmssName string) ([]driver.ScaleSetVM, error) {
	key, ok := m.findScaleSetKey(subscription, resourceGroup, vmssName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", vmssName)
	}

	set, _ := m.scaleSets.Get(key)

	out := make([]driver.ScaleSetVM, len(set.Instances))
	copy(out, set.Instances)

	return out, nil
}

// GetScaleSetVM returns a single materialized VM of a scale set by instanceId.
func (m *Mock) GetScaleSetVM(_ context.Context, subscription, resourceGroup, vmssName, instanceID string) (*driver.ScaleSetVM, error) {
	key, ok := m.findScaleSetKey(subscription, resourceGroup, vmssName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", vmssName)
	}

	set, _ := m.scaleSets.Get(key)

	for i := range set.Instances {
		if set.Instances[i].InstanceID == instanceID {
			vm := set.Instances[i]
			return &vm, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q has no instance %q", vmssName, instanceID)
}

// DeleteScaleSetVM removes one instance from a scale set and decrements its
// effective capacity, so a follow-up list reports one fewer VM.
//
//cloudemu:operation arm
func (m *Mock) DeleteScaleSetVM(ctx context.Context, subscription, resourceGroup, vmssName, instanceID string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/virtualMachineScaleSets/virtualMachines",
		vmssName, instanceID)

	key, ok := m.findScaleSetKey(subscription, resourceGroup, vmssName)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", vmssName)
	}

	found := false

	m.scaleSets.Update(key, func(s *driver.ScaleSet) *driver.ScaleSet {
		for i := range s.Instances {
			if s.Instances[i].InstanceID != instanceID {
				continue
			}

			s.Instances = append(s.Instances[:i], s.Instances[i+1:]...)
			s.Capacity = len(s.Instances)
			found = true

			break
		}

		return s
	})

	if !found {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q has no instance %q", vmssName, instanceID)
	}

	return nil
}

// PowerScaleSetVM applies a per-instance power action (start / poweroff /
// deallocate / restart / reimage) to one VM of a scale set, updating its power
// state. Unknown actions are rejected with InvalidArgument.
//
//cloudemu:operation arm
func (m *Mock) PowerScaleSetVM(_ context.Context, subscription, resourceGroup, vmssName, instanceID, action string) error {
	key, ok := m.findScaleSetKey(subscription, resourceGroup, vmssName)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", vmssName)
	}

	power, perr := powerStateForAction(action)
	if perr != nil {
		return perr
	}

	found := false

	m.scaleSets.Update(key, func(s *driver.ScaleSet) *driver.ScaleSet {
		for i := range s.Instances {
			if s.Instances[i].InstanceID == instanceID {
				s.Instances[i].PowerState = power
				found = true

				break
			}
		}

		return s
	})

	if !found {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q has no instance %q", vmssName, instanceID)
	}

	return nil
}

// PowerScaleSet applies a power action to every instance of a scale set, or to
// the subset named by instanceIDs when non-empty, mirroring the whole-VMSS ARM
// power actions (Start / PowerOff / Deallocate / Restart / Reimage). It updates
// each affected instance's power state so a subsequent instanceView reflects it.
// Returns NotFound when the scale set (or a named instance) does not exist and
// InvalidArgument for an unknown action.
//
//cloudemu:operation arm
func (m *Mock) PowerScaleSet(_ context.Context, subscription, resourceGroup, vmssName, action string, instanceIDs []string) error {
	key, ok := m.findScaleSetKey(subscription, resourceGroup, vmssName)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", vmssName)
	}

	power, perr := powerStateForAction(action)
	if perr != nil {
		return perr
	}

	targets := instanceIDSet(instanceIDs)
	matched := make(map[string]bool, len(instanceIDs))

	m.scaleSets.Update(key, func(s *driver.ScaleSet) *driver.ScaleSet {
		for i := range s.Instances {
			if targets != nil && !targets[s.Instances[i].InstanceID] {
				continue
			}

			s.Instances[i].PowerState = power
			matched[s.Instances[i].InstanceID] = true
		}

		return s
	})

	if targets != nil {
		for _, id := range instanceIDs {
			if !matched[id] {
				return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q has no instance %q", vmssName, id)
			}
		}
	}

	return nil
}

// instanceIDSet returns the membership set for a subset power request, or nil
// when instanceIDs is omitted. Real Azure targets every instance by omitting
// instanceIds entirely (an explicit list targets exactly that subset); there is
// no all-instances sentinel value.
func instanceIDSet(ids []string) map[string]bool {
	if len(ids) == 0 {
		return nil
	}

	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}

	return set
}

// UpdateScaleSet merge-patches a stored VMSS and returns the full updated
// resource. Returns NotFound when no scale set with that name exists.
//
//nolint:gocritic // patch mirrors a request-scoped value passed once per call.
func (m *Mock) UpdateScaleSet(
	_ context.Context, subscription, resourceGroup, name string, patch driver.ScaleSetPatch,
) (*driver.ScaleSet, error) {
	key, ok := m.findScaleSetKey(subscription, resourceGroup, name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", name)
	}

	var out driver.ScaleSet

	m.scaleSets.Update(key, func(s *driver.ScaleSet) *driver.ScaleSet {
		applyScaleSetPatch(s, patch)
		out = *s

		return s
	})

	return &out, nil
}

// applyScaleSetPatch merges the supplied mutable fields into s in place.
//
//nolint:gocritic // patch mirrors a request-scoped value passed once per call.
func applyScaleSetPatch(s *driver.ScaleSet, patch driver.ScaleSetPatch) {
	if patch.Tags != nil {
		s.Tags = patch.Tags
	}

	if patch.SKUName != "" {
		s.SKUName = patch.SKUName
	}

	if patch.SKUTier != "" {
		s.SKUTier = patch.SKUTier
	}

	if patch.Priority != "" {
		s.Priority = patch.Priority
	}

	if patch.LicenseType != "" {
		s.LicenseType = patch.LicenseType
	}

	if patch.Capacity != nil {
		s.Capacity = int(*patch.Capacity)
		s.CapacityZero = *patch.Capacity == 0
		s.Instances = reconcileScaleSetVMs(s.Instances, s.Capacity)
	}
}

// powerStateForAction maps a per-instance power action verb to the power state
// the instance settles in. start/restart/reimage leave the VM running;
// poweroff stops it (allocated); deallocate releases the compute.
func powerStateForAction(action string) (string, error) {
	switch strings.ToLower(action) {
	case "start", "restart", "reimage":
		return scaleSetVMRunning, nil
	case "poweroff":
		return scaleSetVMStopped, nil
	case "deallocate":
		return scaleSetVMDeallocated, nil
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument, "unsupported scale-set VM power action %q", action)
	}
}

// DeleteScaleSet removes a stored VMSS by name (ARM VMSS Delete). Returns
// NotFound when no scale set with that name exists.
//
//cloudemu:operation arm
func (m *Mock) DeleteScaleSet(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/virtualMachineScaleSets", name)

	key, ok := m.findScaleSetKey(subscription, resourceGroup, name)
	if !ok || !m.scaleSets.Delete(key) {
		return cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %q not found", name)
	}

	return nil
}

// GetScaleSet returns one stored VMSS. Its name does not depend on case.
func (m *Mock) GetScaleSet(_ context.Context, subscription, resourceGroup, name string) (*driver.ScaleSet, error) {
	for _, s := range m.scaleSets.SortedValues() {
		if strings.EqualFold(s.Name, name) && (s.Subscription == "" || matchesOrAny(s.Subscription, subscription)) &&
			(s.ResourceGroup == "" || matchesOrAny(s.ResourceGroup, resourceGroup)) {
			out := *s

			return &out, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "virtualMachineScaleSet %s not found", name)
}

// LatestScaleSetUpgrade implements driver.ScaleSets.
//
//cloudemu:name GetScaleSet
func (m *Mock) LatestScaleSetUpgrade(ctx context.Context, subscription, resourceGroup, name string) error {
	if _, err := m.GetScaleSet(ctx, subscription, resourceGroup, name); err != nil {
		return err
	}

	return cerrors.NewReasonf(cerrors.NotFound, driver.AzureReasonNotFound,
		"no rolling upgrade has been run for virtualMachineScaleSet %s", name)
}

// fillScaleSetDefaults gives restored scale sets the values that a create fills
// in now and older states can miss.
func (m *Mock) fillScaleSetDefaults() {
	for _, key := range m.scaleSets.Keys() {
		m.scaleSets.Update(key, func(s *driver.ScaleSet) *driver.ScaleSet {
			out := *s
			out.Location = cmp.Or(out.Location, defaultLocation)
			out.Instances = slices.Clone(out.Instances)

			for i := range out.Instances {
				vm := &out.Instances[i]
				vm.ProvisioningState = cmp.Or(vm.ProvisioningState, "Succeeded")
				vm.PowerState = cmp.Or(vm.PowerState, scaleSetVMRunning)
			}

			return &out
		})
	}
}

// ListScaleSets returns every stored VMSS.
func (m *Mock) ListScaleSets(_ context.Context) ([]driver.ScaleSet, error) {
	stored := m.scaleSets.SortedValues()

	out := make([]driver.ScaleSet, 0, len(stored))
	for _, s := range stored {
		out = append(out, *s)
	}

	return out, nil
}
