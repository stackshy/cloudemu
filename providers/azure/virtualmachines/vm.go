// Package virtualmachines provides an in-memory mock implementation of Azure Virtual Machines.
package virtualmachines

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/statemachine"
	"github.com/stackshy/cloudemu/v2/services/compute/computeengine"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time checks that Mock implements driver.Compute and, when a real
// compute engine is wired, the optional driver.ConsoleReader capability.
var (
	_ driver.Compute                 = (*Mock)(nil)
	_ driver.ConsoleReader           = (*Mock)(nil)
	_ driver.AzureVMController       = (*Mock)(nil)
	_ driver.AzureDiskUpdater        = (*Mock)(nil)
	_ driver.KeyPairGenerator        = (*Mock)(nil)
	_ driver.AzureDiskAccessor       = (*Mock)(nil)
	_ driver.AzureSSHKeyUpdater      = (*Mock)(nil)
	_ driver.AzureScopedSSHKeys      = (*Mock)(nil)
	_ driver.AzureDiskDeleteOptioner = (*Mock)(nil)
)

const (
	ipSegmentSize  = 256
	stateAvailable = "available"
	stateInUse     = "in-use"
	// identityTypeNone mirrors the ARM ResourceIdentityType "None" value: no
	// managed identity attached.
	identityTypeNone = "None"
	// emulatorTenantID is the single Azure AD directory all emulated
	// resources belong to.
	emulatorTenantID = "11111111-1111-1111-1111-111111111111"
)

type lifecycleTransition struct {
	intermediateState string
	finalState        string
	metricValues      []float64
	errVerb           string
	// powerState is the Azure power state the instance settles into after the
	// transition ("running"/"stopped"/"deallocated"). Empty leaves it unchanged.
	powerState string
	// idempotentPowerStates are the Azure PowerState values the instance may
	// already be in for which this action is a true no-op. Real Azure
	// documents Start/PowerOff/Deallocate as always succeeding (200/202):
	// no state-conflict error is documented for calling them on a VM already
	// at (or past) the target power level (MS Learn: rest/api/compute/
	// virtual-machines/start, .../deallocate). Nil for actions (Reboot,
	// Terminate) that are not idempotent on the settled state.
	idempotentPowerStates []string
}

var (
	// vmMetricNames are the Azure Monitor metric names auto-seeded for every VM,
	// order-aligned with runningMetricValues/zeroMetricValues so both seed paths
	// (emitInstanceMetrics, emitLifecycleMetrics) share one list and cannot drift.
	// The trailing two match the memory metrics real Azure publishes under
	// Microsoft.Compute/virtualMachines.
	vmMetricNames = []string{ //nolint:gochecknoglobals // package-level config
		"Percentage CPU", "Network In Total", "Network Out Total",
		"Disk Read Operations/Sec", "Disk Write Operations/Sec",
		"Available Memory Percentage", "Available Memory Bytes",
	}
	// vmMetricUnits are the Azure Monitor units of each metric, from the
	// Microsoft.Compute/virtualMachines supported-metrics reference.
	vmMetricUnits = map[string]string{ //nolint:gochecknoglobals // package-level config
		"Percentage CPU": "Percent", "Network In Total": "Bytes", "Network Out Total": "Bytes",
		"Disk Read Operations/Sec": "CountPerSecond", "Disk Write Operations/Sec": "CountPerSecond",
		"Available Memory Percentage": "Percent", "Available Memory Bytes": "Bytes",
	}
	// The trailing two values are the memory metrics: ~60% available and 4 GiB.
	runningMetricValues = []float64{25.0, 1024.0, 512.0, 100.0, 50.0, 60.0, 4294967296.0} //nolint:gochecknoglobals // fixtures
	zeroMetricValues    = []float64{0.0, 0.0, 0.0, 0.0, 0.0, 0.0, 0.0}                    //nolint:gochecknoglobals // fixtures

	startTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState:     driver.StatePending,
		finalState:            driver.StateRunning,
		metricValues:          runningMetricValues,
		errVerb:               "start",
		powerState:            powerStateRunning,
		idempotentPowerStates: []string{powerStateRunning},
	}
	stopTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState:     driver.StateStopping,
		finalState:            driver.StateStopped,
		metricValues:          zeroMetricValues,
		errVerb:               "stop",
		powerState:            powerStateDeallocated,
		idempotentPowerStates: []string{powerStateDeallocated},
	}
	powerOffTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState:     driver.StateStopping,
		finalState:            driver.StateStopped,
		metricValues:          zeroMetricValues,
		errVerb:               "power off",
		powerState:            powerStateStopped,
		idempotentPowerStates: []string{powerStateStopped, powerStateDeallocated},
	}
	deallocateTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState:     driver.StateStopping,
		finalState:            driver.StateStopped,
		metricValues:          zeroMetricValues,
		errVerb:               "deallocate",
		powerState:            powerStateDeallocated,
		idempotentPowerStates: []string{powerStateDeallocated},
	}
	rebootTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StateRestarting,
		finalState:        driver.StateRunning,
		metricValues:      runningMetricValues,
		errVerb:           "reboot",
		powerState:        powerStateRunning,
	}
	terminateTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StateShuttingDown,
		finalState:        driver.StateTerminated,
		metricValues:      zeroMetricValues,
		errVerb:           "terminate",
	}
)

// Azure power states we track distinctly from the lifecycle state, so a
// PowerOff'd VM (stopped, still allocated) is reported apart from a Deallocated
// one (compute released).
const (
	powerStateRunning     = "running"
	powerStateStopped     = "stopped"
	powerStateDeallocated = "deallocated"
)

type instanceData struct {
	ID             string
	ImageID        string
	InstanceType   string
	State          string
	PrivateIP      string
	PublicIP       string
	SubnetID       string
	VPCID          string
	SecurityGroups []string
	Tags           map[string]string
	LaunchTime     string
	OSType         string
	Priority       string
	LicenseType    string
	Zones          []string
	Region         string
	ResourceGroup  string
	// PowerState is the Azure power state ("running"/"stopped"/"deallocated").
	PowerState string
	// Generalized is true once the VM has been generalized (Azure Generalize
	// action), a precondition for capturing it into a reusable image.
	Generalized bool
	// Identity is the resolved managed-identity block, nil when no identity
	// is attached.
	Identity *driver.ManagedIdentity
	// Plan is the marketplace purchase plan the VM was created from
	// (VirtualMachine.plan), nil for a first-party image. Immutable after create.
	Plan *driver.MarketplacePlan
	// ComputerName and AdminUsername are the osProfile values fixed at create.
	ComputerName  string
	AdminUsername string
	// engineBacked is true when a real config.ComputeEngine backs this
	// instance, so Terminate deprovisions it and console output is read from
	// the engine rather than synthesized.
	engineBacked bool
	// bootScript is what the engine ran at launch, to run it again after a
	// restore. Set only with an engine.
	bootScript string
	// NICRefs are the network interfaces this instance was attached to at
	// launch (networkProfile.networkInterfaces), so Terminate knows which NICs
	// to detach (clearing their properties.virtualMachine back-reference).
	// Empty when no NetworkLookup is wired or the VM referenced no NICs.
	NICRefs []driver.AzureNICRef
	// NetworkInterfaceIDs are the ARM ids of the interfaces, as the caller gave them.
	NetworkInterfaceIDs []string
}

type asgData struct {
	config   driver.AutoScalingGroup
	policies *memstore.Store[driver.ScalingPolicy] //clonegen:share
}

// Mock is an in-memory mock implementation of the Azure Virtual Machines service.
type Mock struct {
	containers.Reporter

	instances    *memstore.Store[*instanceData]
	asgs         *memstore.Store[*asgData]
	spotRequests *memstore.Store[*driver.SpotInstanceRequest]
	templates    *memstore.Store[*driver.LaunchTemplate]
	volumes      *memstore.Store[*driver.VolumeInfo]
	snapshots    *memstore.Store[*driver.SnapshotInfo]
	images       *memstore.Store[*driver.ImageInfo]
	keyPairs     *memstore.Store[*driver.KeyPairInfo]
	scaleSets    *memstore.Store[*driver.ScaleSet]
	diskAccess   *memstore.Store[string]
	// vmExtensions holds VM extensions keyed by instance id and name.
	vmExtensions *memstore.Store[*driver.AzureVMExtension]
	// availabilitySets is keyed by subscription, resource group and name.
	availabilitySets *memstore.Store[*driver.AzureAvailabilitySet]
	// proximityPlacementGroups and diskEncryptionSets are keyed the same way.
	proximityPlacementGroups *memstore.Store[*driver.AzureProximityPlacementGroup]
	diskEncryptionSets       *memstore.Store[*driver.AzureDiskEncryptionSet]
	// hostGroups, reservationGroups and galleries are keyed the same way;
	// their children add the parent's name before their own.
	hostGroups           *memstore.Store[*driver.AzureDedicatedHostGroup]
	dedicatedHosts       *memstore.Store[*driver.AzureDedicatedHost]
	reservationGroups    *memstore.Store[*driver.AzureCapacityReservationGroup]
	capacityReservations *memstore.Store[*driver.AzureCapacityReservation]
	galleries            *memstore.Store[*driver.AzureGallery]
	galleryImages        *memstore.Store[*driver.AzureGalleryImage]
	galleryImageVersions *memstore.Store[*driver.AzureGalleryImageVersion]
	// treeMu makes each parent/child check and its write one step for host
	// groups, reservation groups and galleries, so a child create cannot land
	// in a parent that a concurrent delete has just found empty.
	treeMu sync.Mutex
	// keyPairMu makes a scoped SSH key create-or-replace (existence check
	// plus write) and a scoped update one step, so concurrent PUTs of one
	// name cannot interleave their checks and writes, and a tags-only
	// update cannot restore a stale publicKey tag over a concurrent PUT.
	keyPairMu sync.Mutex
	sm        *statemachine.Machine
	opts      *config.Options
	// subscriptionExists is the configuration until the factory wires the store.
	subscriptionExists func(subscription string) bool
	ipCounter          atomic.Int64
	volCounter         atomic.Int64
	snapCounter        atomic.Int64
	imgCounter         atomic.Int64
	monitoring         mondriver.Monitoring
	// network checks the network interfaces of a VM and keeps their
	// virtualMachine back-reference in sync with its lifecycle, and keyVault is
	// where a disk encryption set's key is. Each is nil until the provider
	// factory wires it, and its checks are skipped until then.
	network  NetworkLookup
	keyVault KeyVault
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// armNameTag mirrors server/azure/virtualmachines.armNameTag: the tag key the
// ARM wire handler stores the caller's ARM resource name under (the driver
// itself indexes instances by an internally generated id, not the ARM name).
// It is duplicated here, not imported, because the driver layer must not
// depend on the wire server layer.
const armNameTag = "cloudemu:azureName"

// armResourceID builds the full Azure ARM resource id for inst, the same
// shape (and value) that a real armmonitor client sees in a metrics query's
// resourceUri path. Metrics are stamped with this as the "resourceId"
// dimension so Microsoft.Insights/metrics can scope a query to one resource.
// When inst was created directly through the portable driver (no ARM name
// tag recorded), the internal instance id is used instead.
func (m *Mock) armResourceID(inst *instanceData) string {
	return armResourceIDIn(cmp.Or(inst.Tags[subTag], m.opts.AccountID), inst)
}

// armResourceIDIn is the ARM resource id of inst in subscription.
func armResourceIDIn(subscription string, inst *instanceData) string {
	name := inst.Tags[armNameTag]
	if name == "" {
		name = inst.ID
	}

	return idgen.AzureID(subscription, inst.ResourceGroup, "Microsoft.Compute", "virtualMachines", name)
}

func (m *Mock) emitInstanceMetrics(ctx context.Context, inst *instanceData) {
	if m.monitoring == nil {
		return
	}

	lt, err := time.Parse("2006-01-02T15:04:05Z", inst.LaunchTime)
	if err != nil {
		lt = m.opts.Clock.Now()
	}

	resourceID := m.armResourceID(inst)

	var data []mondriver.MetricDatum

	// Backfill 5 datapoints per metric going backward from launch time so they
	// land in the recent past. Forward-dating would place them in the future,
	// where a metrics query ending at "now" filters them out. A freshly-run VM
	// is running, so it seeds the running values.
	for i, metricName := range vmMetricNames {
		for j := 0; j < 5; j++ {
			ts := lt.Add(-time.Duration(j) * time.Minute)
			data = append(data, mondriver.MetricDatum{
				Namespace:  "Microsoft.Compute/virtualMachines",
				MetricName: metricName,
				Value:      runningMetricValues[i],
				Unit:       vmMetricUnits[metricName],
				Dimensions: map[string]string{"resourceId": resourceID},
				Timestamp:  ts,
			})
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

func (m *Mock) emitLifecycleMetrics(ctx context.Context, inst *instanceData, values []float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	resourceID := m.armResourceID(inst)
	data := make([]mondriver.MetricDatum, len(vmMetricNames))

	for i, metricName := range vmMetricNames {
		data[i] = mondriver.MetricDatum{
			Namespace:  "Microsoft.Compute/virtualMachines",
			MetricName: metricName,
			Value:      values[i],
			Unit:       vmMetricUnits[metricName],
			Dimensions: map[string]string{"resourceId": resourceID},
			Timestamp:  now,
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// New creates a new Azure Virtual Machines mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		instances:    memstore.New[*instanceData](),
		asgs:         memstore.New[*asgData](),
		spotRequests: memstore.New[*driver.SpotInstanceRequest](),
		templates:    memstore.New[*driver.LaunchTemplate](),
		volumes:      memstore.New[*driver.VolumeInfo](),
		snapshots:    memstore.New[*driver.SnapshotInfo](),
		images:       memstore.New[*driver.ImageInfo](),
		keyPairs:     memstore.New[*driver.KeyPairInfo](),
		scaleSets:    memstore.New[*driver.ScaleSet](),
		diskAccess:   memstore.New[string](),
		vmExtensions: memstore.New[*driver.AzureVMExtension](),

		availabilitySets: memstore.New[*driver.AzureAvailabilitySet](),

		proximityPlacementGroups: memstore.New[*driver.AzureProximityPlacementGroup](),
		diskEncryptionSets:       memstore.New[*driver.AzureDiskEncryptionSet](),

		hostGroups:           memstore.New[*driver.AzureDedicatedHostGroup](),
		dedicatedHosts:       memstore.New[*driver.AzureDedicatedHost](),
		reservationGroups:    memstore.New[*driver.AzureCapacityReservationGroup](),
		capacityReservations: memstore.New[*driver.AzureCapacityReservation](),
		galleries:            memstore.New[*driver.AzureGallery](),
		galleryImages:        memstore.New[*driver.AzureGalleryImage](),
		galleryImageVersions: memstore.New[*driver.AzureGalleryImageVersion](),

		sm:   statemachine.New(driver.VMTransitions()),
		opts: opts,

		subscriptionExists: scope.OneOf(opts.AccountID, opts.AzureSubscriptions),
	}
}

func (m *Mock) nextIP() string {
	n := m.ipCounter.Add(1)
	return fmt.Sprintf("10.0.%d.%d", n/ipSegmentSize, n%ipSegmentSize)
}

// toInstance returns a deep copy of d as a driver.Instance, with non-nil tag
// and security-group containers.
func toInstance(d *instanceData) driver.Instance {
	out := driver.Instance{
		ID: d.ID, ImageID: d.ImageID, InstanceType: d.InstanceType, State: d.State,
		PrivateIP: d.PrivateIP, PublicIP: d.PublicIP, SubnetID: d.SubnetID, VPCID: d.VPCID,
		SecurityGroups: d.SecurityGroups, Tags: d.Tags, LaunchTime: d.LaunchTime,
		OSType: d.OSType, Priority: d.Priority, LicenseType: d.LicenseType,
		Zones: d.Zones, NetworkInterfaceIDs: d.NetworkInterfaceIDs,
		Region: d.Region, ResourceGroup: d.ResourceGroup,
		PowerState:  d.PowerState,
		Generalized: d.Generalized,
		Identity:    d.Identity,
		Plan:        d.Plan,
	}.Clone()

	if out.SecurityGroups == nil {
		out.SecurityGroups = []string{}
	}

	if out.Tags == nil {
		out.Tags = map[string]string{}
	}

	return out
}

// copyPlan copies a caller's MarketplacePlan before it is stored, so the
// caller cannot change the stored instance through it.
func copyPlan(in *driver.MarketplacePlan) *driver.MarketplacePlan {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}

// resolveIdentity normalizes a caller-supplied managed identity: for a
// system-assigned identity it synthesizes a deterministic principal/tenant
// GUID pair (as Azure does on assignment), and for each user-assigned
// identity it synthesizes a deterministic principal/client GUID pair, keyed
// by the seed (the owning instance's id) so the same instance always reports
// the same identity across GET/List. A nil or "None" identity resolves to
// nil (no identity attached).
func resolveIdentity(in *driver.ManagedIdentity, seed string) *driver.ManagedIdentity {
	if in == nil || in.Type == "" || strings.EqualFold(in.Type, identityTypeNone) {
		return nil
	}

	out := &driver.ManagedIdentity{Type: in.Type}

	if strings.Contains(strings.ToLower(in.Type), "systemassigned") {
		out.PrincipalID = idgen.SyntheticGUID("principal/vm/" + seed)
		out.TenantID = emulatorTenantID
	}

	if len(in.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]driver.UserAssignedIdentity, len(in.UserAssigned))

		for id := range in.UserAssigned {
			out.UserAssigned[id] = driver.UserAssignedIdentity{
				PrincipalID: idgen.SyntheticGUID("principal/uai/" + id),
				ClientID:    idgen.SyntheticGUID("client/uai/" + id),
			}
		}
	}

	return out
}

// RunInstances creates and starts the specified number of virtual machine instances.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) RunInstances(ctx context.Context, cfg driver.InstanceConfig, count int) ([]driver.Instance, error) {
	if count <= 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "count must be greater than 0")
	}

	// Bound the requested count so an oversized MaxCount can't drive an
	// unbounded slice allocation (real providers cap instances per call).
	const maxRunInstances = 1000
	if count > maxRunInstances {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "count %d exceeds the maximum of %d per call", count, maxRunInstances)
	}

	if err := m.checkPlacement(&cfg); err != nil {
		return nil, err
	}

	vmID := m.armResourceID(&instanceData{ResourceGroup: cfg.ResourceGroup, Tags: cfg.Tags})

	nics, nicIDs, err := m.resolveNICs(m.nicContext(ctx, cfg.Tags, &cfg), &cfg, vmID)
	if err != nil {
		return nil, err
	}

	results := make([]driver.Instance, 0, count)

	// created tracks the instances already fully provisioned in this batch, so a
	// mid-batch engine failure can roll them back rather than orphaning live
	// containers and half-tracked instances (real Azure creates the VM or none).
	created := make([]*instanceData, 0, count)

	for i := 0; i < count; i++ {
		id := idgen.GenerateID("vm-")

		tags := make(map[string]string, len(cfg.Tags))

		for k, v := range cfg.Tags {
			tags[k] = v
		}

		sg := make([]string, len(cfg.SecurityGroups))
		copy(sg, cfg.SecurityGroups)

		zones := append([]string(nil), cfg.Zones...)

		inst := &instanceData{
			ID: id, ImageID: cfg.ImageID, InstanceType: cfg.InstanceType,
			State: driver.StatePending, PrivateIP: m.nextIP(), SubnetID: cfg.SubnetID,
			SecurityGroups: sg, Tags: tags,
			LaunchTime:    m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
			OSType:        cfg.OSType,
			Priority:      cfg.Priority,
			LicenseType:   cfg.LicenseType,
			Zones:         zones,
			Region:        cfg.Region,
			ResourceGroup: cfg.ResourceGroup,
			PowerState:    powerStateRunning,
			ComputerName:  cfg.ComputerName,
			AdminUsername: cfg.AdminUsername,

			NetworkInterfaceIDs: slices.Clone(nicIDs),
		}

		inst.Identity = resolveIdentity(cfg.Identity, id)
		inst.Plan = copyPlan(cfg.Plan)

		if err := m.provisionInstance(ctx, inst, &cfg, nics); err != nil {
			m.rollbackInstances(ctx, created)

			return nil, err
		}

		// Settle to running before publishing the record: once it is in the
		// store, only Update and Mutate may change it.
		m.sm.SetState(id, driver.StatePending)
		_ = m.sm.Transition(id, driver.StateRunning)
		inst.State = driver.StateRunning

		m.instances.Set(id, inst)
		results = append(results, toInstance(inst))
		created = append(created, inst)
		m.emitInstanceMetrics(ctx, inst)
	}

	return results, nil
}

// provisionInstance backs inst with a real compute engine when one is
// configured and attaches nics. A failure
// leaves nothing of inst behind. The engine runs the decoded customData as the
// boot script and may surface a reachable IP that overrides the synthetic one.
func (m *Mock) provisionInstance(ctx context.Context, inst *instanceData, cfg *driver.InstanceConfig, nics []driver.AzureNICRef) error {
	if engine := m.opts.ComputeEngine; engine != nil {
		di := driver.Instance{ID: inst.ID, ImageID: inst.ImageID, PrivateIP: inst.PrivateIP}
		if err := computeengine.Provision(ctx, engine, &di, cfg); err != nil {
			return err
		}

		inst.PrivateIP = di.PrivateIP
		inst.engineBacked = true
		inst.bootScript = cfg.UserData
	}

	if err := m.attachNICs(m.nicContext(ctx, inst.Tags, cfg), inst, nics); err != nil {
		m.rollbackInstances(ctx, []*instanceData{inst})

		return err
	}

	return nil
}

// attachNICs attaches each of refs to inst, setting the NIC's
// properties.virtualMachine back-reference to inst's ARM resource id, and
// records what was attached on inst.NICRefs so a later Terminate knows what
// to detach. It is a no-op when no NetworkLookup is wired. A failure partway
// through (e.g. a NIC already attached to a different VM) rolls back the NICs
// already attached during this call before returning the error, so a failed
// RunInstances never leaves a NIC dangling on a VM that was never created.
func (m *Mock) attachNICs(ctx context.Context, inst *instanceData, refs []driver.AzureNICRef) error {
	if m.network == nil || len(refs) == 0 {
		return nil
	}

	vmID := m.armResourceID(inst)
	attached := make([]driver.AzureNICRef, 0, len(refs))

	for _, ref := range refs {
		if err := m.attachNIC(ctx, ref, vmID); err != nil {
			for _, done := range attached {
				_ = m.network.DetachNetworkInterface(ctx, done.ResourceGroup, done.Name, vmID)
			}

			return err
		}

		attached = append(attached, ref)
	}

	inst.NICRefs = attached

	return nil
}

// detachNICs clears the virtualMachine back-reference of every NIC inst was
// attached to at launch, best-effort: every ref is attempted and failures are
// aggregated rather than stopping partway, so a Terminate always releases
// every NIC it can. It is a no-op when no NetworkLookup is wired. It only reads
// inst; the caller drops inst.NICRefs through the store.
func (m *Mock) detachNICs(ctx context.Context, inst *instanceData) error {
	if m.network == nil || len(inst.NICRefs) == 0 {
		return nil
	}

	vmID := m.armResourceID(inst)

	var errs []error

	for _, ref := range inst.NICRefs {
		if err := m.network.DetachNetworkInterface(ctx, ref.ResourceGroup, ref.Name, vmID); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// reconcileNICs brings inst's attached network interfaces into line with the
// desired set a PUT CreateOrUpdate supplied in networkProfile.networkInterfaces
// (Azure's full-replace on the network profile). NICs newly present in desired
// are attached (setting their properties.virtualMachine back-reference); NICs
// inst still holds but that are no longer desired are detached (clearing it, so
// they return to Unattached and can be deleted); NICs in both are left as-is
// (attach is idempotent on the same VM). New NICs are attached first, with
// rollback of just those on failure, before any detach runs, so a failed
// attach (e.g. a NIC already attached to another VM) leaves the VM's existing
// attachments untouched. It only reads inst; the caller stores the desired
// set as inst.NICRefs, whose first entry stays the primary NIC. A no-op when
// no NetworkLookup is wired.
func (m *Mock) reconcileNICs(ctx context.Context, inst *instanceData, desired []driver.AzureNICRef) error {
	vmID := m.armResourceID(inst)
	desiredSet := nicRefSet(desired)

	if err := m.attachNewNICs(ctx, vmID, nicRefSet(inst.NICRefs), desired); err != nil {
		return err
	}

	return m.detachRemovedNICs(ctx, vmID, inst.NICRefs, desiredSet)
}

// nicRefSet indexes a slice of NIC references as a set, for membership tests
// during reconcile.
func nicRefSet(refs []driver.AzureNICRef) map[driver.AzureNICRef]bool {
	set := make(map[driver.AzureNICRef]bool, len(refs))
	for _, ref := range refs {
		set[ref] = true
	}

	return set
}

// attachNewNICs attaches every desired NIC not already present in current
// (deduping repeats within desired), rolling back only the NICs it attached
// during this call if one fails, so a failed attach leaves the VM's existing
// attachments untouched.
func (m *Mock) attachNewNICs(
	ctx context.Context, vmID string, current map[driver.AzureNICRef]bool, desired []driver.AzureNICRef,
) error {
	seen := make(map[driver.AzureNICRef]bool, len(desired))
	attached := make([]driver.AzureNICRef, 0, len(desired))

	for _, ref := range desired {
		if seen[ref] || current[ref] {
			seen[ref] = true

			continue
		}

		seen[ref] = true

		if err := m.attachNIC(ctx, ref, vmID); err != nil {
			for _, done := range attached {
				_ = m.network.DetachNetworkInterface(ctx, done.ResourceGroup, done.Name, vmID)
			}

			return err
		}

		attached = append(attached, ref)
	}

	return nil
}

// detachRemovedNICs detaches every currently-attached NIC absent from
// desiredSet, best-effort: every removal is attempted so one failure doesn't
// strand the rest still holding a stale back-reference.
func (m *Mock) detachRemovedNICs(
	ctx context.Context, vmID string, current []driver.AzureNICRef, desiredSet map[driver.AzureNICRef]bool,
) error {
	var errs []error

	for _, ref := range current {
		if desiredSet[ref] {
			continue
		}

		if err := m.network.DetachNetworkInterface(ctx, ref.ResourceGroup, ref.Name, vmID); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// rollbackInstances best-effort tears down instances already provisioned earlier
// in a RunInstances batch that then failed: every NIC the instance attached at
// launch is detached (so no NIC keeps a virtualMachine back-reference to a VM
// that's about to vanish, which would strand it as permanently "in use"), each
// engine-backed instance is deprovisioned (so no live container remains) and
// every instance is dropped from the store and the state machine (so no
// half-tracked state remains).
func (m *Mock) rollbackInstances(ctx context.Context, created []*instanceData) {
	engine := m.opts.ComputeEngine

	for _, inst := range created {
		_ = m.detachNICs(ctx, inst)

		if inst.engineBacked {
			di := driver.Instance{ID: inst.ID}
			_ = computeengine.Deprovision(ctx, engine, &di)
		}

		m.instances.Delete(inst.ID)
		m.sm.Remove(inst.ID)
	}
}

// transitionInstances walks each VM through t. The state machine step and the
// record edit happen together under the store lock, so a concurrent writer
// (a tag PATCH, another power action) never stores a copy taken in between.
// Metrics are sent after the lock is released.
func (m *Mock) transitionInstances(ctx context.Context, instanceIDs []string, t *lifecycleTransition) error {
	for _, id := range instanceIDs {
		var (
			after *instanceData
			emit  bool
		)

		found, err := m.instances.Mutate(id, func(p **instanceData) error {
			var err error

			emit, err = m.applyTransition(*p, t)
			after = *p

			return err
		})
		if !found {
			return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
		}

		if err != nil {
			return err
		}

		if emit {
			m.emitLifecycleMetrics(ctx, after, t.metricValues)
		}
	}

	return nil
}

// applyTransition moves inst (a private copy) and its state machine entry
// through t and says whether the step changed anything worth a metric.
func (m *Mock) applyTransition(inst *instanceData, t *lifecycleTransition) (bool, error) {
	// The lifecycle state machine is already settled at this action's target
	// state (e.g. Start on an already-running VM, or PowerOff after
	// Deallocate, both settle at driver.StateStopped). Walking the FSM again
	// would hit an illegal same-state edge, but real Azure treats the action
	// as idempotent, so short-circuit instead of erroring.
	if inst.State == t.finalState && isIdempotentPowerState(t) {
		if isIdempotent(inst.PowerState, t.idempotentPowerStates) || t.powerState == "" {
			return false, nil
		}

		inst.PowerState = t.powerState

		return true, nil
	}

	if err := m.sm.Transition(inst.ID, t.intermediateState); err != nil {
		return false, cerrors.Newf(cerrors.FailedPrecondition, "cannot %s instance %q: %v", t.errVerb, inst.ID, err)
	}

	_ = m.sm.Transition(inst.ID, t.finalState)
	inst.State = t.finalState

	if t.powerState != "" {
		inst.PowerState = t.powerState
	}

	return true, nil
}

// isIdempotentPowerState reports whether t is one of the power actions
// (Start/Stop/PowerOff/Deallocate) that Azure documents as idempotent on the
// settled state, as opposed to Reboot/Terminate which always act.
func isIdempotentPowerState(t *lifecycleTransition) bool {
	return len(t.idempotentPowerStates) > 0
}

func isIdempotent(state string, idempotentStates []string) bool {
	for _, s := range idempotentStates {
		if state == s {
			return true
		}
	}

	return false
}

// StartInstances starts the specified stopped virtual machine instances.
//
//cloudemu:operation arm
func (m *Mock) StartInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &startTransition)
}

// StopInstances stops the specified running virtual machine instances.
//
//cloudemu:operation arm
func (m *Mock) StopInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &stopTransition)
}

// PowerOff stops the guest OS of an instance while keeping the VM allocated
// (Azure PowerState/stopped). Unlike Deallocate, the compute is not released.
//
//cloudemu:operation arm
func (m *Mock) PowerOff(ctx context.Context, instanceID string) error {
	return m.transitionInstances(ctx, []string{instanceID}, &powerOffTransition)
}

// Deallocate stops the guest OS and releases the allocated compute of an
// instance (Azure PowerState/deallocated).
//
//cloudemu:operation arm
func (m *Mock) Deallocate(ctx context.Context, instanceID string) error {
	return m.transitionInstances(ctx, []string{instanceID}, &deallocateTransition)
}

// UpdateInstance overwrites the mutable configuration of an existing instance
// in place, preserving its ID, launch time, IP, and current power state. It
// backs the idempotent ARM CreateOrUpdate PUT so a repeated PUT updates the VM
// rather than provisioning a duplicate.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateInstance(ctx context.Context, instanceID string, cfg driver.InstanceConfig) error {
	inst, found := m.instances.Get(instanceID)
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	cfg.Tags = replaceTags(inst.Tags, cfg.Tags)

	if err := m.checkPlacement(&cfg); err != nil {
		return err
	}

	if err := checkSameAvailabilitySet(inst, &cfg); err != nil {
		return err
	}

	// Reconcile networkProfile.networkInterfaces before mutating the rest of the
	// config, so an unattachable NIC (already attached to another VM) aborts the
	// whole PUT rather than half-applying it. Only when the request actually
	// supplied a networkProfile (>=1 NIC): an omitted/empty set on a PUT leaves
	// the existing NICs untouched (no wipe), mirroring applyDataDisks'
	// present-vs-omitted discriminator for data disks.
	nicCtx := m.nicContext(ctx, inst.Tags, &cfg)

	nics, nicIDs, err := m.resolveNICs(nicCtx, &cfg, m.armResourceID(inst))
	if err != nil {
		return err
	}

	setNICs := len(nics) > 0
	if setNICs {
		if err := m.reconcileNICs(nicCtx, inst, nics); err != nil {
			return err
		}
	}

	if ok := m.instances.Update(instanceID, func(cur *instanceData) *instanceData {
		applyMutableConfig(cur, cfg, instanceID)

		if setNICs {
			cur.NICRefs, cur.NetworkInterfaceIDs = slices.Clone(nics), slices.Clone(nicIDs)
		}

		return cur
	}); !ok {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return nil
}

// applyMutableConfig overwrites inst's mutable fields from a PUT CreateOrUpdate
// cfg (the whole-body replace UpdateInstance backs). Empty scalars leave the
// corresponding field untouched; Priority/LicenseType and Tags are always
// replaced. A nil cfg.Identity preserves the existing identity (the request
// omitted the block); a non-nil one (including an explicit "None") replaces it.
// NIC reconciliation is handled separately by reconcileNICs before this runs.
//
//nolint:gocritic // hugeParam: cfg mirrors the driver-interface config shape.
func applyMutableConfig(inst *instanceData, cfg driver.InstanceConfig, instanceID string) {
	if cfg.InstanceType != "" {
		inst.InstanceType = cfg.InstanceType
	}

	if cfg.ImageID != "" {
		inst.ImageID = cfg.ImageID
	}

	if cfg.SubnetID != "" {
		inst.SubnetID = cfg.SubnetID
	}

	if cfg.OSType != "" {
		inst.OSType = cfg.OSType
	}

	inst.Priority = cfg.Priority
	inst.LicenseType = cfg.LicenseType

	if len(cfg.Zones) > 0 {
		inst.Zones = append([]string(nil), cfg.Zones...)
	}

	if cfg.Region != "" {
		inst.Region = cfg.Region
	}

	inst.Tags = copyTags(cfg.Tags)

	if cfg.Identity != nil {
		inst.Identity = resolveIdentity(cfg.Identity, instanceID)
	}

	// Plan is immutable in real Azure: a re-PUT that resends it is a no-op, and
	// an omitted plan preserves the existing one (mirroring Identity above).
	if cfg.Plan != nil {
		inst.Plan = copyPlan(cfg.Plan)
	}
}

// replaceTags returns tags in place of the tags of a VM. The name and the
// subscription stay: they are part of the VM's id, which an update never changes.
func replaceTags(current, tags map[string]string) map[string]string {
	out := copyTags(tags)

	for _, key := range []string{armNameTag, subTag} {
		if v := current[key]; v != "" {
			if out == nil {
				out = map[string]string{}
			}

			out[key] = v
		}
	}

	return out
}

// PatchInstance applies an ARM PATCH Update (BeginUpdate) to an existing
// instance. Only the fields the request supplied are applied: a non-empty
// VMSize resizes the VM, a non-nil Identity replaces the identity block, and a
// non-nil Tags map REPLACES the existing tags wholesale: real Azure's PATCH
// tags is a full replace, not a merge, despite PATCH otherwise reading as a
// merge-patch (this is a well-documented Azure Compute quirk; see the sibling
// SQL-VM UpdateTags). The internal ARM-name tag is preserved across the
// replace since it is never part of the caller-supplied patch.Tags and
// findByName depends on it surviving a tag PATCH. Everything else (priority,
// licenseType, image, zones, …) is left untouched, unlike UpdateInstance's
// full-config replace. A PATCH that changes osProfile.computerName or
// osProfile.adminUsername is refused: both are fixed when the VM is created.
func (m *Mock) PatchInstance(_ context.Context, instanceID string, patch driver.AzureVMPatch) error {
	found, err := m.instances.Mutate(instanceID, func(instp **instanceData) error {
		inst := *instp
		if err := rejectOSProfileChange(inst, patch); err != nil {
			return err
		}

		if patch.VMSize != "" {
			inst.InstanceType = patch.VMSize
		}

		if patch.Tags != nil {
			inst.Tags = replaceTags(inst.Tags, patch.Tags)
		}

		if patch.Identity != nil {
			inst.Identity = resolveIdentity(patch.Identity, instanceID)
		}

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

// rejectOSProfileChange refuses a PATCH that changes the computer name or the
// admin user name. Both are fixed when the VM is created.
func rejectOSProfileChange(inst *instanceData, patch driver.AzureVMPatch) error {
	if patch.AdminUsername != nil && inst.AdminUsername != "" && *patch.AdminUsername != inst.AdminUsername {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonPropertyChangeNotAllowed,
			"Changing property 'properties.osProfile.adminUsername' is not allowed.")
	}

	if patch.ComputerName != nil && inst.ComputerName != "" && *patch.ComputerName != inst.ComputerName {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonPropertyChangeNotAllowed,
			"Changing property 'properties.osProfile.computerName' is not allowed.")
	}

	return nil
}

// GeneralizeInstance marks an instance as generalized (Azure Generalize
// action), a precondition for capturing it into a reusable image. Real Azure
// requires the VM to be stopped or deallocated first: generalizing a running VM
// is rejected. It is otherwise idempotent: generalizing an already-generalized
// (and still stopped/deallocated) VM succeeds.
func (m *Mock) GeneralizeInstance(_ context.Context, instanceID string) error {
	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error {
		if power := (*p).PowerState; power != powerStateStopped && power != powerStateDeallocated {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed,
				"the virtual machine must be stopped or deallocated before it can be generalized")
		}

		(*p).Generalized = true

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

// RebootInstances reboots the specified running virtual machine instances.
//
//cloudemu:operation arm
func (m *Mock) RebootInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &rebootTransition)
}

// TerminateInstances terminates the specified virtual machine instances.
//
//cloudemu:operation arm
func (m *Mock) TerminateInstances(ctx context.Context, instanceIDs []string) error {
	if err := m.transitionInstances(ctx, instanceIDs, &terminateTransition); err != nil {
		return err
	}

	// Cascade the attached managed disks per each attachment's ARM deleteOption
	// (recorded as VolumeInfo.DeleteOnTermination): a disk with the flag set is
	// deleted with the VM, one without it is detached (returned to Unattached).
	m.cascadeTerminatedVolumes(ctx, instanceIDs)
	m.dropExtensions(instanceIDs)

	for _, id := range instanceIDs {
		m.Extensions().DeletedID(ctx, nil, m.vmID(ctx, id))
	}

	// Tear down the real backing for any engine-backed instances. Every id is now
	// Terminated (transitionInstances verified they exist), so this is best-effort:
	// continue through the whole batch and aggregate errors, otherwise one
	// instance's Deprovision failure would strand the rest with a live backing and
	// no API path to clean it up.
	var errs []error

	for _, id := range instanceIDs {
		if err := m.releaseBacking(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// releaseBacking detaches the NICs of a terminated VM and deprovisions its
// engine backing, then records both through the store. The NIC and engine
// calls run without the store lock.
func (m *Mock) releaseBacking(ctx context.Context, id string) error {
	inst, ok := m.instances.Get(id)
	if !ok {
		return nil
	}

	var errs []error

	if err := m.detachNICs(ctx, inst); err != nil {
		errs = append(errs, err)
	}

	deprovisioned := false

	if inst.engineBacked {
		di := driver.Instance{ID: inst.ID}
		if err := computeengine.Deprovision(ctx, m.opts.ComputeEngine, &di); err != nil {
			errs = append(errs, err)
		} else {
			deprovisioned = true
		}
	}

	_, _ = m.instances.Mutate(id, func(p **instanceData) error {
		(*p).NICRefs = nil

		if deprovisioned {
			(*p).engineBacked = false
		}

		return nil
	})

	return errors.Join(errs...)
}

// cascadeTerminatedVolumes settles every managed disk attached to a
// now-terminated instance per its ARM deleteOption: a disk whose attachment set
// DeleteOnTermination=true is DELETED with the VM, one without it is returned to
// the Unattached state (attachment cleared). The delete-vs-detach decision and
// the mutation happen under one store-lock span (UpdateOrDelete re-reads the
// attachment at mutation time) so a concurrent DetachVolume that cleared the
// attachment first is observed here and the disk is not wrongly deleted.
func (m *Mock) cascadeTerminatedVolumes(ctx context.Context, instanceIDs []string) {
	terminated := make(map[string]bool, len(instanceIDs))
	for _, id := range instanceIDs {
		terminated[id] = true
	}

	for _, volID := range m.volumes.Keys() {
		armID := m.volumeID(ctx, volID)
		deleted := false

		m.volumes.UpdateOrDelete(volID, func(v *driver.VolumeInfo) (*driver.VolumeInfo, bool) {
			if v.AttachedTo == "" || !terminated[v.AttachedTo] {
				return v, true
			}

			if v.DeleteOnTermination {
				deleted = true
				return v, false
			}

			cp := *v
			cp.State = stateAvailable
			cp.AttachedTo = ""
			cp.Device = ""
			cp.DeleteOnTermination = false

			return &cp, true
		})

		if deleted {
			m.Extensions().DeletedID(ctx, nil, armID)
		}
	}
}

// GetConsoleOutput returns the console output the configured compute engine
// captured for the instance's boot script, the boot-diagnostics serial log
// analog. It returns a nil slice when the instance is not engine-backed (no
// real backing produced console output).
func (m *Mock) GetConsoleOutput(ctx context.Context, instanceID string) ([]byte, error) {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	if !inst.engineBacked {
		return nil, nil
	}

	return computeengine.ConsoleOutput(ctx, m.opts.ComputeEngine, instanceID)
}

// AssessPatches runs a patch assessment on an instance and returns its start
// time on the provider clock. No patches are modeled, so it finds none.
//
//cloudemu:operation arm
func (m *Mock) AssessPatches(_ context.Context, instanceID string) (time.Time, error) {
	if _, err := m.runningInstance(instanceID); err != nil {
		return time.Time{}, err
	}

	return m.opts.Clock.Now().UTC(), nil
}

// RunCommand runs a command in the guest of an instance. No guest is modeled,
// so it prints nothing.
//
//cloudemu:operation arm
func (m *Mock) RunCommand(_ context.Context, instanceID string) (*driver.AzureCommandOutput, error) {
	if _, err := m.runningInstance(instanceID); err != nil {
		return nil, err
	}

	return &driver.AzureCommandOutput{}, nil
}

// Reapply provisions an instance against its model again, which leaves it as
// it is.
//
//cloudemu:operation arm
func (m *Mock) Reapply(_ context.Context, instanceID string) error {
	if !m.instances.Has(instanceID) {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return nil
}

// DescribeInstances returns instances matching the given IDs and filters.
func (m *Mock) DescribeInstances(
	ctx context.Context, instanceIDs []string, filters []driver.DescribeFilter, _ ...driver.DescribeInstancesOptions,
) ([]driver.Instance, error) {
	var candidates []*instanceData

	if len(instanceIDs) > 0 {
		for _, id := range instanceIDs {
			if inst, ok := m.instances.Get(id); ok {
				candidates = append(candidates, inst)
			}
		}
	} else {
		for _, inst := range m.instances.All() {
			// A call about one subscription lists the machines of that one. A
			// machine with no recorded subscription is listed in every one.
			if sub := inst.Tags[subTag]; sub == "" || scope.Lists(ctx, sub) {
				candidates = append(candidates, inst)
			}
		}
	}

	results := make([]driver.Instance, 0)

	for _, inst := range candidates {
		if matchesFilters(inst, filters) {
			results = append(results, toInstance(inst))
		}
	}

	return results, nil
}

// ModifyInstance modifies attributes of a stopped virtual machine instance.
// The edit goes to a clone under the store lock, so a concurrent describe or
// snapshot never sees the tag map change under it.
func (m *Mock) ModifyInstance(_ context.Context, instanceID string, input driver.ModifyInstanceInput) error {
	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error {
		return modifyStopped(*p, instanceID, input)
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

// modifyStopped applies a ModifyInstance input to inst, which must be
// stopped.
func modifyStopped(inst *instanceData, instanceID string, input driver.ModifyInstanceInput) error {
	if inst.State != driver.StateStopped {
		return cerrors.Newf(cerrors.FailedPrecondition, "instance %q must be stopped to modify", instanceID)
	}

	if input.InstanceType != "" {
		inst.InstanceType = input.InstanceType
	}

	if len(input.Tags) > 0 && inst.Tags == nil {
		inst.Tags = make(map[string]string, len(input.Tags))
	}

	maps.Copy(inst.Tags, input.Tags)

	return nil
}

func matchesFilters(inst *instanceData, filters []driver.DescribeFilter) bool {
	for _, f := range filters {
		if !matchesSingleFilter(inst, f) {
			return false
		}
	}

	return true
}

func matchesSingleFilter(inst *instanceData, f driver.DescribeFilter) bool {
	switch f.Name {
	case "instance-id":
		return containsValue(f.Values, inst.ID)
	case "instance-type":
		return containsValue(f.Values, inst.InstanceType)
	case "instance-state-name":
		return containsValue(f.Values, inst.State)
	default:
		return matchesTagFilter(inst, f)
	}
}

func matchesTagFilter(inst *instanceData, f driver.DescribeFilter) bool {
	if len(f.Name) > 4 && f.Name[:4] == "tag:" {
		tagKey := f.Name[4:]

		tagVal, ok := inst.Tags[tagKey]
		if !ok || !containsValue(f.Values, tagVal) {
			return false
		}
	}

	return true
}

func containsValue(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}

	return false
}

//cloudemu:operation arm
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateVolume(_ context.Context, cfg driver.VolumeConfig) (*driver.VolumeInfo, error) {
	if err := m.applyCreation(&cfg); err != nil {
		return nil, err
	}

	id := fmt.Sprintf("/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Compute/disks/disk-%d",
		m.volCounter.Add(1))

	volType, err := canonicalDiskSKU(cfg.VolumeType)
	if err != nil {
		return nil, err
	}

	if volType == "" {
		volType = skuPremiumLRS
	}

	vol := &driver.VolumeInfo{
		ID: id, Size: cfg.Size, VolumeType: volType, State: stateAvailable,
		AvailabilityZone: cfg.AvailabilityZone,
		CreatedAt:        m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:             copyTags(cfg.Tags),
		IOPS:             cfg.IOPS,
		Throughput:       cfg.Throughput,
		Tier:             cfg.Tier,
		Location:         cmp.Or(cfg.Location, defaultLocation),
	}
	m.volumes.Set(id, vol)

	result := *vol

	return &result, nil
}

// UpdateVolume mutates an existing managed disk in place (ARM Disks
// CreateOrUpdate on a disk that already exists). It preserves the volume's ID,
// CreatedAt, and current attachment (State/AttachedTo/Device), so the derived
// uniqueId and timeCreated stay stable and an attached disk is not duplicated,
// while updating the mutable cost fields from cfg. A non-zero Size, non-empty
// VolumeType/Tier are applied; IOPS/Throughput and Tags are replaced from cfg
// (PUT is a full resource replacement).
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: cfg mirrors the driver-interface signature.
func (m *Mock) UpdateVolume(_ context.Context, id string, cfg driver.VolumeConfig) (*driver.VolumeInfo, error) {
	if err := m.applyCreation(&cfg); err != nil {
		return nil, err
	}

	var result *driver.VolumeInfo

	found, err := m.volumes.Mutate(id, func(p **driver.VolumeInfo) error {
		if err := applyVolumeUpdate(*p, &cfg); err != nil {
			return err
		}

		result = (*p).Clone()

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "disk %q not found", id)
	}

	if err != nil {
		return nil, err
	}

	return result, nil
}

// applyVolumeUpdate lays a disk PUT over an existing disk.
func applyVolumeUpdate(vol *driver.VolumeInfo, cfg *driver.VolumeConfig) error {
	if err := validateDiskResize(vol.Size, cfg.Size); err != nil {
		return err
	}

	volType, err := canonicalDiskSKU(cfg.VolumeType)
	if err != nil {
		return err
	}

	if cfg.Size != 0 {
		vol.Size = cfg.Size
	}

	if volType != "" {
		vol.VolumeType = volType
	}

	if cfg.Tier != "" {
		vol.Tier = cfg.Tier
	}

	if cfg.Location != "" {
		vol.Location = cfg.Location
	}

	vol.IOPS = cfg.IOPS
	vol.Throughput = cfg.Throughput
	vol.Tags = copyTags(cfg.Tags)

	return nil
}

//cloudemu:operation arm
func (m *Mock) DeleteVolume(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.volumeID(ctx, id))

	vol, ok := m.volumes.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", id)
	}

	if vol.State == stateInUse {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonOperationNotAllowed, "disk %q is attached", id)
	}

	m.volumes.Delete(id)

	return nil
}

func (m *Mock) DescribeVolumes(_ context.Context, ids []string) ([]driver.VolumeInfo, error) {
	return describeResources(m.volumes, ids), nil
}

func (m *Mock) AttachVolume(_ context.Context, volumeID, instanceID, device string) error {
	if _, ok := m.instances.Get(instanceID); !ok {
		return cerrors.Newf(cerrors.NotFound, "VM %q not found", instanceID)
	}

	// The in-use precondition and the mutation must happen under one store-lock
	// span (copy-on-write) so a concurrent AttachVolume/DetachVolume on the same
	// disk cannot race between the check and the write.
	var attachErr error

	ok := m.volumes.Update(volumeID, func(v *driver.VolumeInfo) *driver.VolumeInfo {
		if v.State == stateInUse {
			attachErr = cerrors.NewReasonf(cerrors.FailedPrecondition, driver.AzureReasonConflictingUserInput,
				"disk %q already attached", volumeID)
			return v
		}

		cp := *v
		cp.State = stateInUse
		cp.AttachedTo = instanceID
		cp.Device = device

		return &cp
	})

	if !ok {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return attachErr
}

// DetachVolume detaches a managed disk. instanceID/device are accepted for
// driver-interface parity with AWS; Azure detaches by disk id alone. The
// attachment-scoped DeleteOnTermination flag is cleared on detach (a disk that
// survives its VM is no longer slated for cascade deletion).
func (m *Mock) DetachVolume(_ context.Context, volumeID, _, _ string) error {
	var detachErr error

	ok := m.volumes.Update(volumeID, func(v *driver.VolumeInfo) *driver.VolumeInfo {
		if v.State != stateInUse {
			detachErr = cerrors.Newf(cerrors.FailedPrecondition, "disk %q is not attached", volumeID)
			return v
		}

		cp := *v
		cp.State = stateAvailable
		cp.AttachedTo = ""
		cp.Device = ""
		cp.DeleteOnTermination = false

		return &cp
	})

	if !ok {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return detachErr
}

// SetDiskDeleteOnTermination records a disk attachment's ARM deleteOption on the
// volume (deleteOption "Delete" ⟷ deleteOnTermination true), so VM delete can
// cascade: a true flag deletes the disk with the VM, a false one detaches it.
// It backs the AzureDiskDeleteOptioner capability; the Azure VM wire handler
// calls it after attaching each OS / data disk a VM's storageProfile references.
func (m *Mock) SetDiskDeleteOnTermination(_ context.Context, volumeID string, deleteOnTermination bool) error {
	ok := m.volumes.Update(volumeID, func(v *driver.VolumeInfo) *driver.VolumeInfo {
		cp := *v
		cp.DeleteOnTermination = deleteOnTermination

		return &cp
	})

	if !ok {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return nil
}

// GrantDiskAccess issues a time-bounded SAS URI granting the requested access
// level to a managed disk (Azure Disks beginGetAccess). The synthesized URI
// mirrors the shape of a real managed-disk export SAS: an md-* blob host, a
// signed-start (st) and signed-expiry (se) window derived from durationSeconds,
// and a signed-permission (sp) reflecting the access level.
func (m *Mock) GrantDiskAccess(_ context.Context, volumeID, access string, durationSeconds int) (string, error) {
	vol, ok := m.volumes.Get(volumeID)
	if !ok {
		return "", cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	sas := m.issueSAS(vol.ID, access, durationSeconds)

	m.diskAccess.Set(volumeID, sas)

	return sas, nil
}

// RevokeDiskAccess revokes any SAS access previously granted to a managed disk
// (Azure Disks endGetAccess).
func (m *Mock) RevokeDiskAccess(_ context.Context, volumeID string) error {
	if _, ok := m.volumes.Get(volumeID); !ok {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	m.diskAccess.Delete(volumeID)

	return nil
}

// issueSAS builds a time-bounded blob-style SAS URI for a managed disk or
// snapshot, keyed deterministically by the resource id.
func (m *Mock) issueSAS(id, access string, durationSeconds int) string {
	if durationSeconds <= 0 {
		durationSeconds = defaultAccessSeconds
	}

	now := m.opts.Clock.Now().UTC()

	sum := sha256.Sum256([]byte(id))
	host := "md-" + hex.EncodeToString(sum[:6])
	token := hex.EncodeToString(sum[6:12])

	return fmt.Sprintf(
		"https://%s.blob.storage.azure.net/%s/abcd?sv=2018-03-28&sr=b&si=&sig=cloudemu&st=%s&se=%s&sp=%s",
		host, token,
		now.Format("2006-01-02T15:04:05Z"),
		now.Add(time.Duration(durationSeconds)*time.Second).Format("2006-01-02T15:04:05Z"),
		sasPermission(access),
	)
}

// defaultAccessSeconds is the lifetime of a SAS without a duration.
const defaultAccessSeconds = 3600

// sasPermission maps an Azure disk AccessLevel to the SAS signed-permission
// (sp) code: Write grants read+write ("rw"), everything else read-only ("r").
func sasPermission(access string) string {
	if access == "Write" {
		return "rw"
	}

	return "r"
}

//cloudemu:operation arm
func (m *Mock) CreateSnapshot(_ context.Context, cfg driver.SnapshotConfig) (*driver.SnapshotInfo, error) {
	vol, ok := m.volumes.Get(cfg.VolumeID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "disk %q not found", cfg.VolumeID)
	}

	id := fmt.Sprintf("/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Compute/snapshots/snap-%d",
		m.snapCounter.Add(1))

	snap := &driver.SnapshotInfo{
		ID: id, VolumeID: cfg.VolumeID, State: "completed", Description: cfg.Description,
		Size: vol.Size, CreatedAt: m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags: copyTags(cfg.Tags),
	}
	m.snapshots.Set(id, snap)

	result := *snap

	return &result, nil
}

//cloudemu:operation arm
func (m *Mock) DeleteSnapshot(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.snapshotID(ctx, id))

	if !m.snapshots.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "snapshot %q not found", id)
	}

	m.diskAccess.Delete(id)

	return nil
}

func (m *Mock) DescribeSnapshots(_ context.Context, ids []string) ([]driver.SnapshotInfo, error) {
	return describeResources(m.snapshots, ids), nil
}

//nolint:gocritic // hugeParam: cfg mirrors the driver-interface signature.
func (m *Mock) CreateImage(_ context.Context, cfg driver.ImageConfig) (*driver.ImageInfo, error) {
	switch {
	case cfg.InstanceID != "":
		if _, ok := m.instances.Get(cfg.InstanceID); !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "VM %q not found", cfg.InstanceID)
		}
	case cfg.OSDiskID != "":
		// Disk-sourced image: OSDiskID is the source disk's ARM ID, not a driver
		// volume key. ImageSource checks that the disk exists. Azure also requires
		// the OS disk's osType and osState here; a VM capture has neither in the
		// request and derives them from the VM.
		if err := validateImageOSDisk(cfg.OSType, cfg.OSState); err != nil {
			return nil, err
		}
	default:
		return nil, cerrors.New(cerrors.InvalidArgument, "image requires a source VM or OS disk")
	}

	id := fmt.Sprintf("/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Compute/images/img-%d",
		m.imgCounter.Add(1))

	img := &driver.ImageInfo{
		ID: id, Name: cfg.Name, State: stateAvailable, Description: cfg.Description,
		CreatedAt:  m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:       copyTags(cfg.Tags),
		OSDiskID:   cfg.OSDiskID,
		OSType:     cfg.OSType,
		OSState:    cfg.OSState,
		DiskSizeGB: cfg.DiskSizeGB,
	}
	fillImageDisk(img)
	m.images.Set(id, img)

	result := *img

	return &result, nil
}

// validateImageOSDisk requires the two values Azure demands on the OS disk of an
// image made from a disk or snapshot, with no default for either.
func validateImageOSDisk(osType, osState string) error {
	if err := oneOf("osDisk.osType", &osType, "", osTypeWindows, osTypeLinux); err != nil {
		return err
	}

	return oneOf("osDisk.osState", &osState, "", osStateGeneralized, osStateSpecialized)
}

const reservedImageTagPrefix = "cloudemu:"

// UpdateImageTags atomically updates the user tags of an existing image in place,
// backing the Azure Microsoft.Compute/images PATCH. A nil tags map leaves user
// tags untouched; a non-nil map (including an empty map) replaces user tags
// wholesale. Existing cloudemu:-prefixed bookkeeping tags are always preserved
// and cannot be overwritten by caller-supplied keys.
func (m *Mock) UpdateImageTags(_ context.Context, id string, tags map[string]string) (*driver.ImageInfo, error) {
	var result driver.ImageInfo

	ok := m.images.Update(id, func(cur *driver.ImageInfo) *driver.ImageInfo {
		updated := *cur
		if tags == nil {
			updated.Tags = copyTags(cur.Tags)
		} else {
			merged := make(map[string]string, len(tags)+len(cur.Tags))

			for k, v := range tags {
				if strings.HasPrefix(k, reservedImageTagPrefix) {
					continue
				}

				merged[k] = v
			}

			for k, v := range cur.Tags {
				if strings.HasPrefix(k, reservedImageTagPrefix) {
					merged[k] = v
				}
			}

			updated.Tags = merged
		}

		result = updated
		result.Tags = copyTags(updated.Tags)

		return &updated
	})
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "image %q not found", id)
	}

	return &result, nil
}

//cloudemu:operation arm
func (m *Mock) DeregisterImage(ctx context.Context, id string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.imageID(ctx, id))

	if !m.images.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "image %q not found", id)
	}

	return nil
}

func (m *Mock) DescribeImages(_ context.Context, ids []string) ([]driver.ImageInfo, error) {
	return describeResources(m.images, ids), nil
}

// validateSSHPublicKey refuses a public key value that is not a valid SSH
// public key, as Azure does. An empty value is allowed: it means no key
// material was supplied, and the caller mints or keeps its own.
//
// ssh.ParseAuthorizedKey alone is not enough: it reads a whole
// authorized_keys file — skipping lines it cannot read and stopping after
// the first key — so "hello\nssh-ed25519 ..." would pass and the junk would
// be stored with the key. A publicKey is a single key line: past one
// trailing line ending (the form ssh.MarshalAuthorizedKey emits) it must
// contain no further line breaks, parse with no authorized_keys options,
// and leave no remainder.
func validateSSHPublicKey(publicKey string) error {
	if publicKey == "" {
		return nil
	}

	line := publicKey

	switch {
	case strings.HasSuffix(line, "\r\n"):
		line = line[:len(line)-len("\r\n")]
	case strings.HasSuffix(line, "\n"), strings.HasSuffix(line, "\r"):
		line = line[:len(line)-1]
	}

	if line == "" || strings.ContainsAny(line, "\r\n") {
		return cerrors.New(cerrors.InvalidArgument, "publicKey is not a valid SSH public key")
	}

	_, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || len(options) > 0 || strings.TrimSpace(string(rest)) != "" {
		return cerrors.New(cerrors.InvalidArgument, "publicKey is not a valid SSH public key")
	}

	return nil
}

// CreateKeyPair creates a new key pair.
func (m *Mock) CreateKeyPair(_ context.Context, cfg driver.KeyPairConfig) (*driver.KeyPairInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "key pair name must not be empty")
	}

	if err := validateSSHPublicKey(cfg.Tags[publicKeyTag]); err != nil {
		return nil, err
	}

	key := m.keyPairKey(cfg.Tags[subTag], cfg.Tags[rgTag], cfg.Name)
	if _, ok := m.keyPairs.Get(key); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "key pair %q already exists", cfg.Name)
	}

	keyType := cfg.KeyType
	if keyType == "" {
		keyType = keyTypeRSA
	}

	// A supplied key (carried in the publicKeyTag tag, validated above) is
	// the stored PublicKey, so a direct create and a later update with the
	// same key agree; without one the provider mints its placeholder.
	publicKey := "mock-public-key-" + cfg.Name
	if supplied := cfg.Tags[publicKeyTag]; supplied != "" {
		publicKey = supplied
	}

	kp := &driver.KeyPairInfo{
		ID:          idgen.AzureID("sub", "rg", "Microsoft.Compute", "sshPublicKeys", cfg.Name),
		Name:        cfg.Name,
		Fingerprint: "fp-" + cfg.Name,
		KeyType:     keyType,
		PublicKey:   publicKey,
		PrivateKey:  "mock-private-key-" + cfg.Name,
		CreatedAt:   m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:        copyTags(cfg.Tags),
	}

	m.keyPairs.Set(key, kp)

	result := *kp

	return &result, nil
}

// GenerateKeyPair generates a fresh RSA key pair server-side for an existing
// sshPublicKey resource (Azure generateKeyPair action). It stores the generated
// public key on the resource and returns both the public key (OpenSSH
// authorized_keys form) and the private key (PEM PKCS#1), the one time the
// private key is disclosed.
func (m *Mock) GenerateKeyPair(_ context.Context, name string) (*driver.KeyPairInfo, error) {
	key, _, _ := m.findKeyPair(name)

	return m.generateKeyPairAt(key, name, keyTypeRSA)
}

func (m *Mock) generateKeyPairAt(key, name, keyType string) (*driver.KeyPairInfo, error) {
	if !m.keyPairs.Has(key) {
		return nil, cerrors.Newf(cerrors.NotFound, "sshPublicKey %q not found", name)
	}

	generate := generateRSAKeyPair
	if keyType == keyTypeEd25519 {
		generate = generateEd25519KeyPair
	}

	pub, priv, err := generate()
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "generate key pair: %v", err)
	}

	// The write runs under keyPairMu, like a scoped create-or-replace and a
	// scoped update, and the publicKey tag is synced to the generated key
	// in the same step: readers prefer the tag over PublicKey, so leaving
	// it in place would keep returning the replaced key.
	m.keyPairMu.Lock()
	defer m.keyPairMu.Unlock()

	return m.editKeyPair(key, name, func(kp *driver.KeyPairInfo) {
		kp.KeyType = keyType
		kp.PublicKey = pub
		kp.PrivateKey = priv
		kp.Fingerprint = "fp-" + name

		syncPublicKeyTag(kp)
	})
}

// editKeyPair changes a stored key pair and returns a copy of the result.
func (m *Mock) editKeyPair(key, name string, fn func(*driver.KeyPairInfo)) (*driver.KeyPairInfo, error) {
	var result *driver.KeyPairInfo

	found, _ := m.keyPairs.Mutate(key, func(p **driver.KeyPairInfo) error {
		fn(*p)
		result = (*p).Clone()

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "sshPublicKey %q not found", name)
	}

	return result, nil
}

// The key types of a key pair.
const (
	keyTypeRSA     = "rsa"
	keyTypeEd25519 = "ed25519"
)

// rsaKeyBits is the modulus size Azure uses for generated SSH key pairs.
const rsaKeyBits = 2048

// generateRSAKeyPair returns a fresh RSA key pair: the public key in OpenSSH
// authorized_keys form and the private key in PEM (PKCS#1) form.
func generateRSAKeyPair() (publicKey, privateKey string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, rsaKeyBits)
	if err != nil {
		return "", "", err
	}

	privPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	sshPub, err := ssh.NewPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", err
	}

	return string(ssh.MarshalAuthorizedKey(sshPub)), string(privPEM), nil
}

// generateEd25519KeyPair returns a fresh Ed25519 key pair: the public key in
// OpenSSH authorized_keys form and the private key in OpenSSH PEM form.
func generateEd25519KeyPair() (publicKey, privateKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}

	privPEM, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return "", "", err
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}

	return string(ssh.MarshalAuthorizedKey(sshPub)), string(pem.EncodeToMemory(privPEM)), nil
}

// UpdateKeyPair updates the public key and/or tags of an existing key pair
// (Azure sshPublicKeys PATCH Update). A nil publicKey leaves the key material
// unchanged; a non-nil tags map replaces the resource's tags.
func (m *Mock) UpdateKeyPair(_ context.Context, name string, publicKey *string, tags map[string]string) (*driver.KeyPairInfo, error) {
	key, _, _ := m.findKeyPair(name)

	return m.updateKeyPairAt(key, name, publicKey, tags)
}

func (m *Mock) updateKeyPairAt(key, name string, publicKey *string, tags map[string]string) (*driver.KeyPairInfo, error) {
	if publicKey != nil {
		if err := validateSSHPublicKey(*publicKey); err != nil {
			return nil, err
		}
	}

	return m.editKeyPair(key, name, func(kp *driver.KeyPairInfo) {
		if publicKey != nil {
			kp.PublicKey = *publicKey
		}

		if tags != nil {
			kp.Tags = copyTags(tags)
		}

		// An unscoped update is a write like the scoped one: re-derive the
		// publicKey tag from the stored key in the same step, so readers
		// preferring the tag never return key material this write replaced
		// or a tag set that dropped it. The scoped create-or-replace calls
		// here under keyPairMu with its effective tags already carrying
		// the key; the resync records the same value.
		if publicKey != nil || tags != nil {
			syncPublicKeyTag(kp)
		}
	})
}

// DeleteKeyPair deletes a key pair by name.
func (m *Mock) DeleteKeyPair(ctx context.Context, name string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, m.keyPairID(ctx, name))

	key, _, ok := m.findKeyPair(name)
	if !ok || !m.keyPairs.Delete(key) {
		return cerrors.Newf(cerrors.NotFound, "key pair %q not found", name)
	}

	return nil
}

// DescribeKeyPairs returns key pairs matching the given names.
func (m *Mock) DescribeKeyPairs(_ context.Context, names []string) ([]driver.KeyPairInfo, error) {
	if len(names) == 0 {
		all := m.keyPairs.All()
		result := make([]driver.KeyPairInfo, 0, len(all))

		for _, kp := range all {
			cp := *kp
			cp.PrivateKey = ""
			result = append(result, cp)
		}

		return result, nil
	}

	var result []driver.KeyPairInfo

	for _, name := range names {
		if _, kp, ok := m.findKeyPair(name); ok {
			cp := *kp
			cp.PrivateKey = ""
			result = append(result, cp)
		}
	}

	return result, nil
}

func describeResources[T any](store *memstore.Store[*T], ids []string) []T {
	if len(ids) == 0 {
		all := store.All()
		result := make([]T, 0, len(all))

		for _, v := range all {
			result = append(result, *v)
		}

		return result
	}

	var result []T

	for _, id := range ids {
		if v, ok := store.Get(id); ok {
			result = append(result, *v)
		}
	}

	return result
}

// ResolveInstance finds a VM by its Azure resource id, which is compared
// without case like every ARM id, or by its driver id. A deleted VM has no
// resource id any more.
func (m *Mock) ResolveInstance(_ context.Context, ref string) (string, error) {
	if m.instances.Has(ref) {
		return ref, nil
	}

	for id, inst := range m.instances.All() {
		if inst.State != driver.StateTerminated && strings.EqualFold(m.clientID(inst), strings.TrimSuffix(ref, "/")) {
			return id, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "instance %s not found", ref)
}

// clientID is the resource id the ARM API returns for inst, in the
// subscription the VM was created in.
func (m *Mock) clientID(inst *instanceData) string {
	if sub := inst.Tags[subTag]; sub != "" {
		return armResourceIDIn(sub, inst)
	}

	return m.armResourceID(inst)
}

// CreateLaunchTemplate creates a new VM image template.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateLaunchTemplate(
	_ context.Context, cfg driver.LaunchTemplateConfig,
) (*driver.LaunchTemplate, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "template name is required")
	}

	if m.templates.Has(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "template %q already exists", cfg.Name)
	}

	tmpl := &driver.LaunchTemplate{
		ID:             idgen.GenerateID("vmtpl-"),
		Name:           cfg.Name,
		Version:        1,
		InstanceConfig: cfg.InstanceConfig,
		CreatedAt:      m.opts.Clock.Now().UTC().Format(timeFormat),
	}

	m.templates.Set(cfg.Name, tmpl)

	result := *tmpl

	return &result, nil
}

// DeleteLaunchTemplate deletes a VM image template by name.
func (m *Mock) DeleteLaunchTemplate(_ context.Context, name string) error {
	if !m.templates.Delete(name) {
		return cerrors.Newf(cerrors.NotFound, "template %q not found", name)
	}

	return nil
}

// GetLaunchTemplate returns a VM image template by name.
func (m *Mock) GetLaunchTemplate(_ context.Context, name string) (*driver.LaunchTemplate, error) {
	tmpl, ok := m.templates.Get(name)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "template %q not found", name)
	}

	result := *tmpl

	return &result, nil
}

// ListLaunchTemplates returns all VM image templates.
func (m *Mock) ListLaunchTemplates(_ context.Context) ([]driver.LaunchTemplate, error) {
	all := m.templates.All()
	results := make([]driver.LaunchTemplate, 0, len(all))

	for _, tmpl := range all {
		results = append(results, *tmpl)
	}

	return results, nil
}
