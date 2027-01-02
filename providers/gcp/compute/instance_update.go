package compute

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// instanceUpdate is a change with what a NIC move adds to it.
type instanceUpdate struct {
	driver.GCPInstanceUpdate

	// member is where a NIC move ends.
	member *netdriver.GCPMembership
	// lease is the subnet IP a NIC move took. The write puts it on the record and
	// sets replaced to the one it found there (see MoveInstanceNICGCP).
	lease    *ipLease
	replaced ipLease
}

// UpdateInstanceGCP applies a change that is allowed in any state.
//
//cloudemu:operation compute
func (m *Mock) UpdateInstanceGCP(_ context.Context, instanceID string, u *driver.GCPInstanceUpdate) error {
	if err := checkTagLabels(fieldLabels, u.Set); err != nil {
		return err
	}

	return m.updateInstance(instanceID, &instanceUpdate{GCPInstanceUpdate: *u}, nil)
}

// UpdateStoppedInstanceGCP applies a change GCE only allows on a TERMINATED
// instance (machine type, service account, CPU platform, name, network). The
// state check and the write happen under one store lock, so a concurrent start
// cannot slip between them. what names the refused change in the error.
//
//cloudemu:operation compute
func (m *Mock) UpdateStoppedInstanceGCP(_ context.Context, instanceID, what string, u *driver.GCPInstanceUpdate) error {
	if err := checkTagLabels(fieldLabels, u.Set); err != nil {
		return err
	}

	return m.updateStopped(instanceID, what, &instanceUpdate{GCPInstanceUpdate: *u})
}

func (m *Mock) updateStopped(instanceID, what string, u *instanceUpdate) error {
	return m.updateInstance(instanceID, u, func(old *instanceData) error {
		if old.State != driver.StateStopped && old.State != driver.StateTerminated {
			return cerrors.Newf(cerrors.FailedPrecondition, "The instance must be stopped before its %s can be changed.", what)
		}

		return nil
	})
}

// updateInstance writes u under the store lock once allowed accepts the record.
func (m *Mock) updateInstance(instanceID string, u *instanceUpdate, allowed func(*instanceData) error) error {
	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error {
		inst := *p

		if err := checkInterface(inst, u.Interface); err != nil {
			return err
		}

		if allowed != nil {
			if err := allowed(inst); err != nil {
				return err
			}
		}

		tags := mergeTags(inst.Tags, u.Set, u.Remove)
		if err := checkMergedLabels(fieldLabels, u.Set, tags); err != nil {
			return err
		}

		u.apply(inst, tags)

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

// apply writes the change to inst.
func (u *instanceUpdate) apply(inst *instanceData, tags map[string]string) {
	inst.Tags = tags

	if u.MachineType != "" {
		inst.InstanceType = u.MachineType
	}

	u.moveNetwork(inst)

	if u.NetworkTags != nil {
		inst.NetworkTags = slices.Clone(*u.NetworkTags)
	}

	if u.ServiceAccount != nil {
		inst.setServiceAccount(u.ServiceAccount)
	}

	if u.PrivateIP != "" {
		inst.PrivateIP = u.PrivateIP
	}
}

// moveNetwork gives inst the address lease and the network of u, if it has them.
func (u *instanceUpdate) moveNetwork(inst *instanceData) {
	if u.lease != nil {
		u.replaced = inst.lease()
		inst.LeasedIP, inst.LeaseHolder = u.lease.ip, u.lease.holder
	}

	if u.member != nil {
		inst.VPCID, inst.NetworkID = u.member.VPCID, u.member.NetworkID
		inst.SubnetworkID, inst.SubnetID = u.member.SubnetworkID, u.member.SubnetworkID
	}
}

func (d *instanceData) setServiceAccount(a *driver.GCPServiceAccount) {
	d.ServiceAccounts, d.ServiceAccountScopes = nil, nil
	if a.Email != "" {
		d.ServiceAccounts, d.ServiceAccountScopes = []string{a.Email}, slices.Clone(a.Scopes)
	}
}

// SimulateMaintenanceEventGCP checks that a host maintenance event can be
// simulated: the instance must be running. The emulator has no host, so the
// instance is unchanged.
//
//cloudemu:operation compute
func (m *Mock) SimulateMaintenanceEventGCP(_ context.Context, instanceID string) error {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if inst.State != driver.StateRunning {
		return cerrors.New(cerrors.FailedPrecondition, "The instance must be running to simulate a maintenance event.")
	}

	return nil
}

// actionRestart is the mostDisruptiveAllowedAction that lets an update restart a
// running instance.
const actionRestart = "RESTART"

// replacement is what a GCPInstanceReplacement changes. restart is set when a
// change only applies to a stopped instance.
type replacement struct {
	instanceUpdate
	restart bool
}

// ReplaceInstanceGCP implements driver.GCPInstanceSettings. The checks, the
// change and the restart are one step under the store lock, so nothing can change
// the instance between the fingerprint check and the write.
//
//cloudemu:operation compute
func (m *Mock) ReplaceInstanceGCP(ctx context.Context, instanceID string, in *driver.GCPInstanceReplacement) error {
	var (
		restarted bool
		labels    map[string]string
	)

	err := m.editInstance(instanceID, func(inst *instanceData) error {
		change, err := m.planReplacement(ctx, inst, in)
		if err != nil {
			return err
		}

		tags := mergeTags(inst.Tags, change.Set, change.Remove)

		restarted = change.restart && inst.State != driver.StateStopped && inst.State != driver.StateTerminated
		if !restarted {
			change.apply(inst, tags)
			return nil
		}

		if !strings.EqualFold(in.MostDisruptiveAction, actionRestart) {
			return cerrors.New(cerrors.InvalidArgument,
				"This update requires a RESTART of the instance. Set mostDisruptiveAllowedAction to RESTART or stop the instance.")
		}

		if _, err = m.moveState(inst, &stopTransition); err != nil {
			return err
		}

		change.apply(inst, tags)
		labels = inst.Tags

		_, err = m.moveState(inst, &startTransition)

		return err
	})
	if err != nil || !restarted {
		return err
	}

	m.emitLifecycleMetrics(ctx, instanceID, labels, stopTransition.metricValues)
	m.emitLifecycleMetrics(ctx, instanceID, labels, startTransition.metricValues)

	return nil
}

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

func invalidField(field, value, why string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': '%s'. %s", field, value, why)
}

// checkFingerprint requires a change to carry the fingerprint in field and
// refuses one that is not current. what names the fingerprint in the error. An
// empty current matches nothing.
func checkFingerprint(field, what, sent, current string) error {
	switch {
	case sent == "":
		return requiredField(field)
	case current == "" || !driver.SameGCPFingerprint(sent, current):
		return cerrors.NewReason(cerrors.FailedPrecondition, netdriver.GCPReasonConditionNotMet,
			what+" does not match; the resource was modified concurrently")
	default:
		return nil
	}
}

// checkInterfaceName refuses an interface an instance does not have.
func checkInterfaceName(name string) error {
	if name == driver.GCPInterfaceName {
		return nil
	}

	return invalidField("networkInterface", name, "No such network interface.")
}

// checkInterface refuses a change to an interface that is not the current one.
func checkInterface(inst *instanceData, ref *driver.GCPInterfaceRef) error {
	if ref == nil {
		return nil
	}

	if err := checkInterfaceName(ref.Name); err != nil {
		return err
	}

	current, now := toInstance(inst), ""
	if nic := driver.GCPInterfaceOf(&current); nic != nil {
		now = nic.Fingerprint()
	}

	return checkFingerprint("fingerprint", "network interface fingerprint", ref.Fingerprint, now)
}

// planReplacement checks in against the instance and returns what it changes.
func (m *Mock) planReplacement(ctx context.Context, inst *instanceData, in *driver.GCPInstanceReplacement) (*replacement, error) {
	current := toInstance(inst)

	if name := inst.Tags[driver.GCPNameTag]; in.Name != "" && in.Name != name {
		return nil, invalidField("resource.name", in.Name, "Use setName to rename an instance.")
	}

	err := checkFingerprint("resource.fingerprint", "fingerprint", in.Fingerprint, driver.GCPInstanceFingerprint(&current))
	if err != nil {
		return nil, err
	}

	if err := checkFixedParts(&current, in); err != nil {
		return nil, err
	}

	if err := checkLabels(fieldResourceLabels, in.Labels); err != nil {
		return nil, err
	}

	change := &replacement{instanceUpdate: instanceUpdate{GCPInstanceUpdate: driver.GCPInstanceUpdate{Set: map[string]string{}}}}

	if err := m.planMachineAndCPU(ctx, change, &current, in); err != nil {
		return nil, err
	}

	if err := planSchedulingAndShielded(change, &current, in); err != nil {
		return nil, err
	}

	planReplacedBlocks(change, &current, in)

	return change, nil
}

func (m *Mock) planMachineAndCPU(
	ctx context.Context, change *replacement, inst *driver.Instance, in *driver.GCPInstanceReplacement,
) error {
	if t := lastSegment(in.MachineType); t != "" && t != inst.InstanceType {
		if err := m.CheckMachineTypeGCP(ctx, inst.Tags[driver.GCPZoneTag], t); err != nil {
			return err
		}

		change.MachineType = t
		change.restart = true
	}

	if err := driver.ValidateGCPMinCPUPlatform(in.MinCPUPlatform); err != nil {
		return err
	}

	now := driver.GCPInstanceExtrasOf(inst.Tags)
	next := in.GCPInstanceExtras
	next.Hostname = now.Hostname

	if next.MinCPUPlatform == "" {
		next.MinCPUPlatform = now.MinCPUPlatform
	}

	change.restart = change.restart || next.MinCPUPlatform != now.MinCPUPlatform
	change.Set[driver.GCPExtrasTag] = encodeTag(next)

	return nil
}

// planSchedulingAndShielded replaces both blocks, an omitted one with the
// defaults. Any difference from the current block needs a restart.
func planSchedulingAndShielded(change *replacement, inst *driver.Instance, in *driver.GCPInstanceReplacement) error {
	sched, err := normalizeScheduling(in.Scheduling)
	if err != nil {
		return err
	}

	shielded := in.Shielded.WithDefaults()

	change.restart = change.restart ||
		encodeTag(sched) != encodeTag(driver.GCPSchedulingOf(inst.Tags)) ||
		!reflect.DeepEqual(driver.GCPShieldedConfigOf(inst.Tags), shielded)
	change.Set[driver.GCPSchedulingTag] = encodeTag(sched)
	change.Set[driver.GCPShieldedTag] = encodeTag(shielded)

	return nil
}

// planReplacedBlocks applies the blocks an update replaces or clears.
func planReplacedBlocks(change *replacement, inst *driver.Instance, in *driver.GCPInstanceReplacement) {
	for k := range inst.Tags {
		if _, keep := in.Labels[k]; !keep && !strings.HasPrefix(k, driver.GCPInternalTagPrefix) {
			change.Remove = append(change.Remove, k)
		}
	}

	for k, v := range in.Labels {
		change.Set[k] = v
	}

	change.NetworkTags = &in.NetworkTags
	change.Set[driver.GCPMetadataTag] = encodeTag(in.Metadata)

	if in.DeletionProtection {
		change.Set[driver.GCPDeletionProtectionTag] = "true"
	} else {
		change.Remove = append(change.Remove, driver.GCPDeletionProtectionTag)
	}

	if in.ServiceAccounts == nil {
		return
	}

	change.restart = change.restart || encodeTag(in.ServiceAccounts) != encodeTag(driver.GCPServiceAccountsOf(inst))
	change.ServiceAccount = &driver.GCPServiceAccount{}

	if len(in.ServiceAccounts) > 0 {
		change.ServiceAccount = &in.ServiceAccounts[0]
	}
}

// checkFixedParts refuses a change of the parts that have methods of their own.
func checkFixedParts(inst *driver.Instance, in *driver.GCPInstanceReplacement) error {
	switch {
	case in.Hostname != "" && in.Hostname != driver.GCPInstanceExtrasOf(inst.Tags).Hostname:
		return invalidField("resource.hostname", in.Hostname, "The hostname cannot be changed.")
	case !sameDisks(driver.GCPInstanceDisksOf(inst.Tags), in.Disks):
		return invalidField("resource.disks", "",
			"Disks cannot be changed with update; use attachDisk, detachDisk or setDiskAutoDelete.")
	case !sameInterfaces(driver.GCPInterfaceOf(inst), in.NetworkInterfaces):
		return invalidField("resource.networkInterfaces", "",
			"Network interfaces cannot be changed with update; use updateNetworkInterface or add and delete access configs.")
	default:
		return nil
	}
}

// kept reports whether a requested value leaves current as it is. An omitted
// value does.
func kept(requested, current string) bool {
	return requested == "" || lastSegment(requested) == lastSegment(current)
}

func sameDisks(current, requested []driver.GCPAttachedDisk) bool {
	if len(current) != len(requested) {
		return false
	}

	for i := range requested {
		c, r := &current[i], &requested[i]

		source := c.Source
		if source == "" {
			source = c.DeviceName
		}

		if r.Boot != c.Boot || r.AutoDelete != c.AutoDelete || !kept(r.DeviceName, c.DeviceName) ||
			!kept(r.Source, source) || !kept(r.Mode, c.Mode) {
			return false
		}
	}

	return true
}

func sameInterfaces(current *driver.GCPNetworkInterface, requested []driver.GCPNetworkInterface) bool {
	if current == nil || len(requested) != 1 {
		return current == nil && len(requested) == 0
	}

	r := &requested[0]

	return kept(r.Network, current.Network) && kept(r.Subnetwork, current.Subnetwork) && kept(r.StackType, current.StackType) &&
		(r.NetworkIP == "" || r.NetworkIP == current.NetworkIP) && sameAliases(current.AliasIPRanges, r.AliasIPRanges) &&
		sameAccessConfigs(current.AccessConfigs, r.AccessConfigs)
}

func sameAliases(current, requested json.RawMessage) bool {
	decode := func(raw json.RawMessage) []any {
		var v []any
		if json.Unmarshal(raw, &v) != nil || len(v) == 0 {
			return nil
		}

		return v
	}

	return reflect.DeepEqual(decode(current), decode(requested))
}

func sameAccessConfigs(current, requested []driver.GCPAccessConfig) bool {
	if len(current) != len(requested) {
		return false
	}

	for i := range requested {
		c, r := &current[i], &requested[i]
		if !kept(r.Name, c.Name) || !kept(r.NatIP, c.NatIP) || !kept(r.NetworkTier, c.NetworkTier) ||
			r.SetPublicPtr != c.SetPublicPtr || r.PublicPtrDomainName != c.PublicPtrDomainName {
			return false
		}
	}

	return true
}
