package compute

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/internal/statemachine"
	"github.com/stackshy/cloudemu/v2/services/compute/computeengine"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// maxLaunchCount bounds one launch call, so an oversized count cannot drive an
// unbounded allocation.
const maxLaunchCount = 1000

// Metric values reported for a running and a stopped instance.
var (
	runningMetrics = []float64{25.0, 1024.0, 512.0, 100.0, 50.0} //nolint:gochecknoglobals // fixture
	stoppedMetrics = []float64{0.0, 0.0, 0.0, 0.0, 0.0}          //nolint:gochecknoglobals // fixture
)

// Priority values the portable InstanceConfig carries. Spot is OCI's
// preemptible instance.
const (
	prioritySpot    = "Spot"
	priorityRegular = "Regular"
)

// defaultBootVolumeGBs is the boot volume size OCI's platform images ship.
const defaultBootVolumeGBs = 50

type instanceData struct {
	ID        string
	ImageID   string
	Shape     string
	State     string
	PrivateIP string
	PublicIP  string
	SubnetID  string
	VCNID     string
	NSGIDs    []string
	// SecurityListIDs are the subnet's security lists. OCI evaluates them
	// alongside the VNIC's NSGs, so both are reported as the instance's
	// security groups and connectivity analysis sees the union.
	SecurityListIDs []string
	Tags            map[string]string
	LaunchTime      string
	OSType          string
	Priority        string
	LicenseType     string
	AD              string
	Managed         bool
	Principal       string
	// EngineBacked is true when a real config.ComputeEngine backs this
	// instance, so its address came from the engine and terminating it has to
	// tear the backing down. Exported so it survives a snapshot.
	EngineBacked bool
}

// RunInstances launches instances, creating a VNIC for each in the requested
// subnet and a boot volume from the image.
//
//cloudemu:operation workrequest
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) RunInstances(ctx context.Context, cfg driver.InstanceConfig, count int) ([]driver.Instance, error) {
	// count is caller-controlled and sizes the allocations below, so it is
	// bounded here rather than in validateLaunch: the guard has to dominate
	// the allocation it protects.
	if count <= 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "count must be greater than 0")
	}

	if count > maxLaunchCount {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"count %d exceeds the maximum of %d per call", count, maxLaunchCount)
	}

	if err := validateLaunch(cfg); err != nil {
		return nil, err
	}

	if err := m.resolveLaunchSource(cfg); err != nil {
		return nil, err
	}

	net := m.networking()
	mon := m.monitoring()
	out := make([]driver.Instance, 0, count)
	// created holds what this batch has already built, so a failure part-way
	// through tears it down instead of orphaning instances, VNICs and boot
	// volumes: real OCI launches the whole batch or none of it.
	created := make([]*instanceData, 0, count)

	for range count {
		// The VNIC is created before m.mu is taken: the VCN mock locks itself
		// and this must not hold Compute's lock across another service.
		at, err := m.place(ctx, net, cfg.SubnetID, cfg.Tags[driver.OCITagDisplayName], "", cfg.SecurityGroups, cfg.Tags)
		if err != nil {
			m.rollbackLaunch(ctx, net, created)

			return nil, err
		}

		inst, err := m.storeInstance(m.callCompartment(ctx), cfg, at)
		if err != nil {
			unplace(ctx, net, at.VNICID)
			m.rollbackLaunch(ctx, net, created)

			return nil, err
		}

		created = append(created, inst)

		if err := m.provision(ctx, &cfg, inst); err != nil {
			m.rollbackLaunch(ctx, net, created)

			return nil, err
		}

		out = append(out, toInstance(inst))

		m.emitMetrics(ctx, mon, inst.ID, m.compartmentOf(inst.ID), runningMetrics)
	}

	return out, nil
}

// provision backs the instance with the configured compute engine, which runs
// the instance's UserData and may surface a reachable address that replaces
// the synthetic one. A no-op when no engine is wired.
func (m *Mock) provision(ctx context.Context, cfg *driver.InstanceConfig, inst *instanceData) error {
	engine := m.opts.ComputeEngine
	if engine == nil {
		return nil
	}

	m.mu.RLock()
	di := driver.Instance{ID: inst.ID, ImageID: inst.ImageID, PrivateIP: inst.PrivateIP}
	m.mu.RUnlock()

	// The engine is a caller-supplied backend, so it runs without m.mu held.
	if err := computeengine.Provision(ctx, engine, &di, cfg); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	inst.PrivateIP = di.PrivateIP
	inst.EngineBacked = true

	return nil
}

// rollbackLaunch best-effort undoes the instances a failed batch already
// created: each engine backing is torn down and each instance is dropped with
// the boot volume, attachments and VNIC it was launched with. A boot volume
// the caller launched from was theirs before the launch and is kept.
func (m *Mock) rollbackLaunch(ctx context.Context, net Networking, created []*instanceData) {
	for _, inst := range created {
		d, _ := m.InstanceDetails(inst.ID)

		vnicID, backed, err := m.removeInstance(inst.ID, d.SourceDetails.SourceType == sourceBootVolume)
		if err != nil {
			continue
		}

		if backed {
			_ = computeengine.Deprovision(ctx, m.opts.ComputeEngine, &driver.Instance{ID: inst.ID})
		}

		unplace(ctx, net, vnicID)
	}
}

// validateLaunch rejects a launch CloudEmu's OCI mock cannot honor. KeyName
// is refused rather than dropped: OCI models no key pair resource, so a
// caller naming one would otherwise get an instance with no key on it.
//
//nolint:gocritic // hugeParam: mirrors RunInstances.
func validateLaunch(cfg driver.InstanceConfig) error {
	if cfg.KeyName != "" {
		return cerrors.New(cerrors.InvalidArgument,
			"OCI has no key pair resource; pass the public key as the ssh_authorized_keys instance metadata entry")
	}

	if cfg.Priority != "" && cfg.Priority != prioritySpot && cfg.Priority != priorityRegular {
		return cerrors.Newf(cerrors.InvalidArgument,
			"unsupported priority %q: OCI offers %q (preemptible) and %q", cfg.Priority, prioritySpot, priorityRegular)
	}

	_, err := launchBootVolumeSize(cfg.Tags)

	return err
}

// launchBootVolumeSize reads the boot volume size a launch asked for, or
// OCI's default when it named none.
func launchBootVolumeSize(tags map[string]string) (int, error) {
	raw, ok := tags[driver.OCITagBootVolumeSizeInGBs]
	if !ok {
		return defaultBootVolumeGBs, nil
	}

	size, err := strconv.Atoi(raw)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "boot volume size %q is not a number", raw)
	}

	if err := checkBootVolumeSize(size); err != nil {
		return 0, err
	}

	return size, nil
}

// resolveLaunchSource checks a launch names a shape and a source that exist:
// an image, or the boot volume of a terminated instance. OCI answers 404 for
// either, so the library path refuses what the wire path does.
//
//nolint:gocritic // hugeParam: mirrors RunInstances.
func (m *Mock) resolveLaunchSource(cfg driver.InstanceConfig) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.shapes.Has(cfg.InstanceType) {
		return cerrors.Newf(cerrors.NotFound, "shape %q not found", cfg.InstanceType)
	}

	if isBootVolumeID(cfg.ImageID) {
		return m.bootVolumeFree(cfg.ImageID)
	}

	if !m.images.Has(cfg.ImageID) {
		return cerrors.Newf(cerrors.NotFound, "image %q not found", cfg.ImageID)
	}

	return nil
}

// isBootVolumeID reports whether a launch source names a boot volume rather
// than an image.
func isBootVolumeID(id string) bool {
	return strings.HasPrefix(id, "ocid1."+typeBootVolume+".")
}

// bootVolumeFree checks a boot volume exists and backs no instance, since a
// boot volume can be attached to only one. The caller holds m.mu.
func (m *Mock) bootVolumeFree(id string) error {
	if !m.bootVolumes.Has(id) {
		return bootVolumeNotFound(id)
	}

	for _, a := range m.bootAttach.All() {
		if a.BootVolumeID == id {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"boot volume %q is already attached to instance %q", id, a.InstanceID)
		}
	}

	return nil
}

// storeInstance writes an instance and everything OCI creates with it: the
// boot volume, its attachment, and the VNIC attachment holding the VNIC. A
// launch from a boot volume attaches that volume instead of creating one.
//
//nolint:gocritic // hugeParam: mirrors RunInstances.
func (m *Mock) storeInstance(compartmentID string, cfg driver.InstanceConfig, at placement) (*instanceData, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	source := driver.OCISourceDetails{SourceType: sourceImage, ID: cfg.ImageID}
	imageID := cfg.ImageID

	if isBootVolumeID(cfg.ImageID) {
		if err := m.bootVolumeFree(cfg.ImageID); err != nil {
			return nil, err
		}

		bv, _ := m.bootVolumes.Get(cfg.ImageID)
		source = driver.OCISourceDetails{SourceType: sourceBootVolume, ID: bv.ID}
		imageID = bv.ImageID
	}

	bootSize, err := launchBootVolumeSize(cfg.Tags)
	if err != nil {
		return nil, err
	}

	tags := copyTags(cfg.Tags)
	delete(tags, driver.OCITagBootVolumeSizeInGBs)

	id := m.newOCID(typeInstance)
	ad := firstOr(cfg.Zones, m.defaultAD())

	inst := &instanceData{
		ID:              id,
		ImageID:         imageID,
		Shape:           cfg.InstanceType,
		State:           driver.StateRunning,
		PrivateIP:       at.PrivateIP,
		PublicIP:        at.PublicIP,
		SubnetID:        at.SubnetID,
		VCNID:           at.VCNID,
		NSGIDs:          copyStrings(cfg.SecurityGroups),
		SecurityListIDs: copyStrings(at.SecurityListIDs),
		Tags:            tags,
		LaunchTime:      m.now(),
		OSType:          cfg.OSType,
		Priority:        cfg.Priority,
		LicenseType:     cfg.LicenseType,
		AD:              ad,
		Managed:         cfg.Managed,
		Principal:       cfg.Principal,
	}

	m.instances.Set(id, inst)
	m.record(id, compartmentID)

	details := driver.OCIInstanceDetails{
		DisplayName:        cfg.Tags[driver.OCITagDisplayName],
		AvailabilityDomain: ad,
		Metadata:           launchMetadata(cfg.UserData),
		SourceDetails:      source,
		IsPreemptible:      cfg.Priority == prioritySpot,
		VNICID:             at.VNICID,
	}

	if source.SourceType == sourceBootVolume {
		details.BootVolumeID = source.ID
	} else {
		details.BootVolumeID = m.newBootVolume(id, ad, imageID, details.DisplayName, bootSize)
	}

	m.attachBootVolume(id, details.BootVolumeID, ad, "")

	if at.VNICID != "" {
		m.addVNICAttachment(id, at, details.DisplayName, 0)
	}

	m.details.Set(id, details)

	return inst, nil
}

// metadataUserData is the metadata key OCI reads an instance's user data from.
const metadataUserData = "user_data"

// launchMetadata carries the portable UserData into OCI's instance metadata,
// which is where cloud-init reads it from.
func launchMetadata(userData string) map[string]string {
	if userData == "" {
		return map[string]string{}
	}

	return map[string]string{metadataUserData: userData}
}

// StartInstances starts stopped instances. Starting a running one is a no-op,
// as OCI's START action is.
//
//cloudemu:operation workrequest
func (m *Mock) StartInstances(ctx context.Context, instanceIDs []string) error {
	return m.transition(ctx, instanceIDs, driver.StateRunning, "start",
		[]string{driver.StateRunning}, runningMetrics)
}

// StopInstances stops running instances. OCI's STOP action on an already
// stopped instance is an IncorrectState conflict rather than the no-op START
// is, so a stopped instance is rejected instead of skipped.
//
//cloudemu:operation workrequest
func (m *Mock) StopInstances(ctx context.Context, instanceIDs []string) error {
	return m.transition(ctx, instanceIDs, driver.StateStopped, "stop", nil, stoppedMetrics)
}

// RebootInstances resets instances, OCI's RESET and SOFTRESET actions.
//
//cloudemu:operation workrequest
func (m *Mock) RebootInstances(ctx context.Context, instanceIDs []string) error {
	return m.transition(ctx, instanceIDs, driver.StateRunning, "reset", nil, runningMetrics)
}

// SoftStopInstance is OCI's SOFTSTOP action. A mock with no guest to ask stops
// the instance like STOP does.
//
//cloudemu:operation workrequest
func (m *Mock) SoftStopInstance(ctx context.Context, id string) error {
	return m.StopInstances(ctx, []string{id})
}

// SoftResetInstance is OCI's SOFTRESET action, RESET for a mock with no guest.
//
//cloudemu:operation workrequest
func (m *Mock) SoftResetInstance(ctx context.Context, id string) error {
	return m.RebootInstances(ctx, []string{id})
}

// TerminateInstances terminates instances, taking their boot volumes with
// them. Use TerminateInstance to keep the boot volume.
//
//cloudemu:operation workrequest
func (m *Mock) TerminateInstances(ctx context.Context, instanceIDs []string) error {
	for _, id := range instanceIDs {
		if err := m.TerminateInstance(ctx, id, false); err != nil {
			return err
		}
	}

	return nil
}

// TerminateInstance terminates one instance, deleting its VNIC and — unless
// the caller preserves it — its boot volume. It is the OCI-shaped terminate:
// the portable one cannot express preserveBootVolume.
//
//cloudemu:operation workrequest
func (m *Mock) TerminateInstance(ctx context.Context, id string, preserveBootVolume bool) error {
	net := m.networking()
	compartmentID := m.compartmentOf(id)

	vnicID, backed, err := m.removeInstance(id, preserveBootVolume)
	if err != nil {
		return err
	}

	unplace(ctx, net, vnicID)
	m.emitMetrics(ctx, m.monitoring(), id, compartmentID, stoppedMetrics)

	if backed {
		return computeengine.Deprovision(ctx, m.opts.ComputeEngine, &driver.Instance{ID: id})
	}

	return nil
}

// GetConsoleOutput returns the console output the configured compute engine
// captured for the instance's boot script. It is empty when no engine backs
// the instance, which is every instance until one is wired.
func (m *Mock) GetConsoleOutput(ctx context.Context, instanceID string) ([]byte, error) {
	m.mu.RLock()
	inst, ok := m.instances.Get(instanceID)
	backed := ok && inst.EngineBacked
	m.mu.RUnlock()

	if !ok {
		return nil, instanceNotFound(instanceID)
	}

	if !backed {
		return nil, nil
	}

	return computeengine.ConsoleOutput(ctx, m.opts.ComputeEngine, instanceID)
}

// removeInstance drops an instance and the resources OCI takes down with it,
// returning the VNIC to delete and whether a real engine backed it, both to
// be acted on once m.mu is released.
func (m *Mock) removeInstance(id string, preserveBootVolume bool) (vnicID string, engineBacked bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, ok := m.instances.Get(id)
	if !ok {
		return "", false, instanceNotFound(id)
	}

	details, _ := m.details.Get(id)

	for _, a := range m.volAttach.All() {
		if a.InstanceID == id {
			m.volAttach.Delete(a.ID)
			m.forget(a.ID)
			m.refreshVolumeAttachment(a.VolumeID)
		}
	}

	for _, a := range m.vnicAttach.All() {
		if a.InstanceID == id {
			m.vnicAttach.Delete(a.ID)
			m.forget(a.ID)
		}
	}

	for _, a := range m.bootAttach.All() {
		if a.InstanceID == id {
			m.bootAttach.Delete(a.ID)
			m.forget(a.ID)
		}
	}

	if !preserveBootVolume && details.BootVolumeID != "" {
		m.bootVolumes.Delete(details.BootVolumeID)
		m.forget(details.BootVolumeID)
	}

	m.instances.Delete(id)
	m.details.Delete(id)
	m.forget(id)

	return details.VNICID, inst.EngineBacked, nil
}

// vmTransitions are the portable VM lifecycle's legal moves, the one source of
// truth EC2 and Azure VMs check against too.
var vmTransitions = statemachine.NewTransitionMap(driver.VMTransitions()) //nolint:gochecknoglobals // immutable table

// reachable reports whether an instance can move from one state to another,
// directly or through the transient state OCI passes on the way (STOPPING,
// STARTING, a reset's reboot), which CloudEmu settles synchronously.
func reachable(from, to string) bool {
	if vmTransitions.IsAllowed(from, to) {
		return true
	}

	for _, via := range vmTransitions[from] {
		if vmTransitions.IsAllowed(via, to) {
			return true
		}
	}

	return false
}

// transition moves instances into a state, rejecting the transitions OCI
// refuses. idempotent names the states where the action is a documented no-op.
func (m *Mock) transition(
	ctx context.Context, instanceIDs []string, to, verb string, idempotent []string, metrics []float64,
) error {
	mon := m.monitoring()
	moved := make([]string, 0, len(instanceIDs))

	if err := m.applyTransition(instanceIDs, to, verb, idempotent, &moved); err != nil {
		return err
	}

	for _, id := range moved {
		m.emitMetrics(ctx, mon, id, m.compartmentOf(id), metrics)
	}

	return nil
}

func (m *Mock) applyTransition(instanceIDs []string, to, verb string, idempotent []string, moved *[]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, id := range instanceIDs {
		inst, ok := m.instances.Get(id)
		if !ok {
			return instanceNotFound(id)
		}

		if contains(idempotent, inst.State) {
			continue
		}

		if !reachable(inst.State, to) {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"cannot %s instance %q in state %q", verb, id, inst.State)
		}

		m.instances.Update(id, func(v *instanceData) *instanceData {
			v.State = to

			return v
		})

		*moved = append(*moved, id)
	}

	return nil
}

// DescribeInstances returns instances matching the given OCIDs, or all if
// empty, narrowed by filters.
func (m *Mock) DescribeInstances(
	ctx context.Context, instanceIDs []string, filters []driver.DescribeFilter, _ ...driver.DescribeInstancesOptions,
) ([]driver.Instance, error) {
	if err := validateFilters(filters); err != nil {
		return nil, err
	}

	net := m.networking()

	m.mu.RLock()

	all := describeResources(m.instances, instanceIDs, func(v *instanceData) *instanceData { return v })
	out := make([]driver.Instance, 0, len(all))
	nsgs := make([][]string, 0, len(all))

	for _, inst := range all {
		if matchesFilters(inst, filters) {
			di := toInstance(inst)
			di.OCPUs, di.MemoryInGBs = m.sizeLocked(inst)
			out = append(out, di)
			nsgs = append(nsgs, copyStrings(inst.NSGIDs))
		}
	}

	m.mu.RUnlock()

	// OCI evaluates a subnet's security lists as they are now, so a list
	// added to the subnet after launch governs the instance too. The VCN mock
	// locks itself, so this runs after m.mu is released.
	for i := range out {
		if lists, ok := currentSecurityLists(ctx, net, out[i].SubnetID); ok {
			groups := make([]string, 0, len(nsgs[i])+len(lists))
			groups = append(groups, nsgs[i]...)
			groups = append(groups, lists...)
			out[i].SecurityGroups = groups
		}
	}

	return out, nil
}

// currentSecurityLists reads the security lists a subnet carries now. It
// reports false when there is no networking to ask or the subnet cannot be
// read, and the caller keeps what it recorded at launch.
func currentSecurityLists(ctx context.Context, net Networking, subnetID string) ([]string, bool) {
	if net == nil || subnetID == "" {
		return nil, false
	}

	subnets, err := net.DescribeSubnets(ctx, []string{subnetID})
	if err != nil || len(subnets) == 0 {
		return nil, false
	}

	return securityListsOf(net, &subnets[0]), true
}

// ModifyInstance changes an instance's shape and freeform tags, OCI's
// UpdateInstance. A running instance may be reshaped: OCI reboots it into the
// new shape, which CloudEmu settles before returning.
//
//cloudemu:operation workrequest
func (m *Mock) ModifyInstance(_ context.Context, instanceID string, input driver.ModifyInstanceInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.instances.Has(instanceID) {
		return instanceNotFound(instanceID)
	}

	if input.InstanceType != "" && !m.shapes.Has(input.InstanceType) {
		return cerrors.Newf(cerrors.NotFound, "shape %q not found", input.InstanceType)
	}

	m.instances.Update(instanceID, func(v *instanceData) *instanceData {
		if input.InstanceType != "" {
			v.Shape = input.InstanceType
		}

		if input.Tags != nil {
			v.Tags = copyTags(input.Tags)
		}

		return v
	})

	return nil
}

// InstanceDetails returns the OCI-only attributes of an instance.
//
//cloudemu:nointercept a part of an answer; no OCI operation
func (m *Mock) InstanceDetails(id string) (driver.OCIInstanceDetails, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	d, ok := m.details.Get(id)

	return d.Clone(), ok
}

// SetInstanceDetails records the OCI-only attributes a launch or update
// carried, which the portable InstanceConfig has no field for.
//
//nolint:gocritic // hugeParam: InstanceDetails is the value type being stored.
func (m *Mock) SetInstanceDetails(id string, d driver.OCIInstanceDetails) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	held, ok := m.details.Get(id)
	if !ok {
		return instanceNotFound(id)
	}

	d = d.Clone()
	// The launch-time facts the caller cannot change are carried over.
	d.BootVolumeID = held.BootVolumeID
	d.VNICID = held.VNICID
	m.details.Set(id, d)

	if d.AvailabilityDomain != "" {
		m.instances.Update(id, func(v *instanceData) *instanceData {
			v.AD = d.AvailabilityDomain

			return v
		})
	}

	return nil
}

// InstancesInCompartment returns the instances in a compartment, which is how
// OCI's ListInstances is scoped.
func (m *Mock) InstancesInCompartment(compartmentID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]string, 0)

	for _, inst := range m.instances.SortedValues() {
		if s, _ := m.scopes.Get(inst.ID); s.Compartment == compartmentID {
			out = append(out, inst.ID)
		}
	}

	return out
}

// sizeLocked returns the OCPUs and memory of inst: what a flexible shape was
// launched with, else the shape's own. Callers hold mu.
func (m *Mock) sizeLocked(inst *instanceData) (ocpus, memoryInGBs float64) {
	shape, _ := m.shapes.Get(inst.Shape)
	ocpus, memoryInGBs = float64(shape.OCPUs), float64(shape.MemoryInGBs)

	if d, ok := m.details.Get(inst.ID); ok && d.ShapeConfig != nil {
		if d.ShapeConfig.OCPUs > 0 {
			ocpus = float64(d.ShapeConfig.OCPUs)
		}

		if d.ShapeConfig.MemoryInGBs > 0 {
			memoryInGBs = float64(d.ShapeConfig.MemoryInGBs)
		}
	}

	return ocpus, memoryInGBs
}

func toInstance(d *instanceData) driver.Instance {
	var operator *driver.OperatorInfo
	if d.Managed {
		operator = &driver.OperatorInfo{Managed: true, Principal: d.Principal}
	}

	groups := make([]string, 0, len(d.NSGIDs)+len(d.SecurityListIDs))
	groups = append(groups, d.NSGIDs...)
	groups = append(groups, d.SecurityListIDs...)

	zones := []string(nil)
	if d.AD != "" {
		zones = []string{d.AD}
	}

	return driver.Instance{
		ID:             d.ID,
		ImageID:        d.ImageID,
		InstanceType:   d.Shape,
		State:          d.State,
		PrivateIP:      d.PrivateIP,
		PublicIP:       d.PublicIP,
		SubnetID:       d.SubnetID,
		VPCID:          d.VCNID,
		SecurityGroups: groups,
		Tags:           copyTags(d.Tags),
		LaunchTime:     d.LaunchTime,
		OSType:         d.OSType,
		Priority:       d.Priority,
		LicenseType:    d.LicenseType,
		Zones:          zones,
		Operator:       operator,
	}
}

// validateFilters rejects a filter this mock does not evaluate, rather than
// returning every instance as though the caller had narrowed nothing.
func validateFilters(filters []driver.DescribeFilter) error {
	for _, f := range filters {
		switch {
		case strings.HasPrefix(f.Name, "tag:"):
		case f.Name == filterInstanceID, f.Name == filterShape,
			f.Name == filterState, f.Name == filterAD, f.Name == filterSubnet:
		default:
			return cerrors.Newf(cerrors.InvalidArgument, "unsupported instance filter %q", f.Name)
		}
	}

	return nil
}

// Filters DescribeInstances evaluates.
const (
	filterInstanceID = "instance-id"
	filterShape      = "shape"
	filterState      = "lifecycle-state"
	filterAD         = "availability-domain"
	filterSubnet     = "subnet-id"
)

func matchesFilters(inst *instanceData, filters []driver.DescribeFilter) bool {
	for _, f := range filters {
		if !matchesFilter(inst, f) {
			return false
		}
	}

	return true
}

func matchesFilter(inst *instanceData, f driver.DescribeFilter) bool {
	switch f.Name {
	case filterInstanceID:
		return contains(f.Values, inst.ID)
	case filterShape:
		return contains(f.Values, inst.Shape)
	case filterState:
		return contains(f.Values, inst.State)
	case filterAD:
		return contains(f.Values, inst.AD)
	case filterSubnet:
		return contains(f.Values, inst.SubnetID)
	default:
		return contains(f.Values, inst.Tags[strings.TrimPrefix(f.Name, "tag:")])
	}
}

func instanceNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
}

func notFoundf(format string, args ...any) error {
	return cerrors.Newf(cerrors.NotFound, format, args...)
}

func contains(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}

	return false
}

func firstOr(values []string, fallback string) string {
	if len(values) > 0 && values[0] != "" {
		return values[0]
	}

	return fallback
}

// ResolveInstance returns ref when it is an instance OCID this service holds.
func (m *Mock) ResolveInstance(_ context.Context, ref string) (string, error) {
	if !m.instances.Has(ref) {
		return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
	}

	return ref, nil
}

// Sort keys and orders of an instance listing.
const (
	sortByTimeCreated = "TIMECREATED"
	sortByDisplayName = "DISPLAYNAME"
	sortAsc           = "ASC"
	sortDesc          = "DESC"
)

// LaunchOCIInstance launches one instance and records its OCI-only attributes.
//
//cloudemu:operation workrequest
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) LaunchOCIInstance(ctx context.Context, spec driver.OCILaunch) (*driver.Instance, error) {
	if err := m.checkLaunch(&spec); err != nil {
		return nil, err
	}

	instances, err := m.RunInstances(scope.WithCompartment(ctx, spec.CompartmentID), spec.Config, 1)
	if err != nil {
		return nil, err
	}

	if err := m.SetInstanceDetails(instances[0].ID, spec.Details); err != nil {
		return nil, err
	}

	return &instances[0], nil
}

// checkLaunch refuses what OCI refuses in a launch request.
func (m *Mock) checkLaunch(spec *driver.OCILaunch) error {
	for _, field := range []struct{ name, value string }{
		{"compartmentId", spec.CompartmentID},
		{"shape", spec.Config.InstanceType},
		{"availabilityDomain", spec.Details.AvailabilityDomain},
		{"createVnicDetails.subnetId", spec.Config.SubnetID},
	} {
		if err := ocierr.Required(field.name, field.value); err != nil {
			return err
		}
	}

	if err := m.checkShapeConfig(spec.Config.InstanceType, spec.Details.ShapeConfig); err != nil {
		return err
	}

	return ocierr.Required("imageId or sourceDetails", spec.Config.ImageID)
}

// checkShapeConfig checks a shapeConfig against the bounds of the shape. An
// unknown shape passes: the launch or update answers 404 for it.
func (m *Mock) checkShapeConfig(name string, cfg *driver.OCIShapeConfig) error {
	shape, ok := m.Shape(name)
	if cfg == nil || !ok {
		return nil
	}

	if !shape.IsFlexible {
		return cerrors.Newf(cerrors.InvalidArgument,
			"shapeConfig is only valid for a flexible shape; %s is fixed", shape.Name)
	}

	if cfg.OCPUs != 0 && (cfg.OCPUs < shape.MinOCPUs || cfg.OCPUs > shape.MaxOCPUs) {
		return cerrors.Newf(cerrors.InvalidArgument, "shapeConfig.ocpus %g is outside %g-%g for %s",
			cfg.OCPUs, shape.MinOCPUs, shape.MaxOCPUs, shape.Name)
	}

	return checkShapeMemory(&shape, cfg)
}

func checkShapeMemory(shape *driver.OCIShape, cfg *driver.OCIShapeConfig) error {
	// Without a choice of OCPUs an instance has the shape's own.
	ocpus := cmp.Or(cfg.OCPUs, shape.OCPUs)

	switch {
	case cfg.MemoryInGBs != 0 && (cfg.MemoryInGBs < shape.MinMemoryInGBs || cfg.MemoryInGBs > shape.MaxMemoryInGBs):
		return cerrors.Newf(cerrors.InvalidArgument, "shapeConfig.memoryInGBs %g is outside %g-%g for %s",
			cfg.MemoryInGBs, shape.MinMemoryInGBs, shape.MaxMemoryInGBs, shape.Name)
	case shape.MaxMemoryPerOCPU != 0 && cfg.MemoryInGBs > ocpus*shape.MaxMemoryPerOCPU:
		return cerrors.Newf(cerrors.InvalidArgument, "shapeConfig.memoryInGBs %g exceeds %g GB per OCPU for %g OCPUs on %s",
			cfg.MemoryInGBs, shape.MaxMemoryPerOCPU, ocpus, shape.Name)
	default:
		return nil
	}
}

// GetOCIInstance implements driver.OCICompute.
func (m *Mock) GetOCIInstance(ctx context.Context, id string) (*driver.Instance, error) {
	found, err := m.DescribeInstances(ctx, []string{id}, nil)
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, notFoundf("instance %s not found", id)
	}

	return &found[0], nil
}

// UpdateOCIInstance implements driver.OCICompute.
//
//cloudemu:operation workrequest
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) UpdateOCIInstance(ctx context.Context, id string, upd driver.OCIInstanceUpdate) (*driver.Instance, error) {
	inst, err := m.GetOCIInstance(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := m.checkShapeConfig(cmp.Or(upd.Shape, inst.InstanceType), upd.ShapeConfig); err != nil {
		return nil, err
	}

	if err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{InstanceType: upd.Shape, Tags: upd.Tags}); err != nil {
		return nil, err
	}

	if err := m.updateDetails(id, &upd); err != nil {
		return nil, err
	}

	return m.GetOCIInstance(ctx, id)
}

// updateDetails folds an update into the stored details and leaves the ones it
// does not name alone.
func (m *Mock) updateDetails(id string, upd *driver.OCIInstanceUpdate) error {
	d, ok := m.InstanceDetails(id)
	if !ok {
		return notFoundf("instance %s not found", id)
	}

	d.DisplayName = cmp.Or(upd.DisplayName, d.DisplayName)
	d.FaultDomain = cmp.Or(upd.FaultDomain, d.FaultDomain)

	if upd.Metadata != nil {
		d.Metadata = upd.Metadata
	}

	if upd.ExtendedMetadata != nil {
		d.ExtendedMetadata = upd.ExtendedMetadata
	}

	if upd.ShapeConfig != nil {
		d.ShapeConfig = upd.ShapeConfig
	} else if shape, ok := m.Shape(upd.Shape); ok && !shape.IsFlexible {
		// A move to a fixed shape takes the shape's own OCPUs and memory.
		d.ShapeConfig = nil
	}

	if upd.AgentConfig != nil {
		d.AgentConfig = upd.AgentConfig
	}

	return m.SetInstanceDetails(id, d)
}

// FindOCIInstances implements driver.OCICompute.
//
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) FindOCIInstances(ctx context.Context, filter driver.OCIInstanceFilter) ([]driver.Instance, error) {
	compare, err := m.instanceOrder(filter.SortBy, filter.SortOrder)
	if err != nil {
		return nil, err
	}

	found, err := m.DescribeInstances(ctx, nil, filter.Filters)
	if err != nil {
		return nil, err
	}

	wanted := scope.Scope{Compartment: filter.CompartmentID}

	found = slices.DeleteFunc(found, func(i driver.Instance) bool {
		return !m.Scope(i.ID).Matches(wanted) || filter.DisplayName != "" && m.displayName(&i) != filter.DisplayName
	})
	slices.SortStableFunc(found, func(a, b driver.Instance) int { return compare(&a, &b) })

	return found, nil
}

func (m *Mock) displayName(i *driver.Instance) string {
	d, _ := m.InstanceDetails(i.ID)

	return cmp.Or(d.DisplayName, i.Tags[driver.OCITagDisplayName])
}

// instanceOrder returns the comparison a listing is sorted by.
func (m *Mock) instanceOrder(sortBy, order string) (func(a, b *driver.Instance) int, error) {
	var compare func(a, b *driver.Instance) int

	switch sortBy {
	case "", sortByTimeCreated:
		order = cmp.Or(order, sortDesc)
		compare = func(a, b *driver.Instance) int {
			return cmp.Or(cmp.Compare(m.Created(a.ID), m.Created(b.ID)), cmp.Compare(a.ID, b.ID))
		}
	case sortByDisplayName:
		compare = func(a, b *driver.Instance) int { return cmp.Compare(m.displayName(a), m.displayName(b)) }
	default:
		return nil, cerrors.New(cerrors.InvalidArgument, "sortBy must be TIMECREATED or DISPLAYNAME")
	}

	switch order {
	case "", sortAsc:
		return compare, nil
	case sortDesc:
		return func(a, b *driver.Instance) int { return compare(b, a) }, nil
	default:
		return nil, cerrors.New(cerrors.InvalidArgument, "sortOrder must be ASC or DESC")
	}
}

// GetOCIVolume implements driver.OCICompute.
func (m *Mock) GetOCIVolume(ctx context.Context, id string) (*driver.VolumeInfo, error) {
	found, err := m.DescribeVolumes(ctx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, notFoundf("volume %s not found", id)
	}

	return &found[0], nil
}

// GetVolumeBackup implements driver.OCICompute.
func (m *Mock) GetVolumeBackup(ctx context.Context, id string, boot bool) (*driver.SnapshotInfo, error) {
	found, err := m.DescribeSnapshots(ctx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, notFoundf("volume backup %s not found", id)
	}

	if _, isBoot, _ := m.VolumeBackupDetails(id); isBoot != boot {
		collection := "volumeBackups"
		if boot {
			collection = "bootVolumeBackups"
		}

		return nil, notFoundf("backup %s is not a %s member", id, collection)
	}

	return &found[0], nil
}
