// Package compute provides an in-memory mock implementation of Google Compute Engine.
package compute

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/seedctx"
	"github.com/stackshy/cloudemu/v2/internal/statemachine"
	"github.com/stackshy/cloudemu/v2/services/compute/computeengine"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock implements driver.Compute and, when a real
// compute engine is wired, serves console output via driver.ConsoleReader.
var (
	_ driver.Compute       = (*Mock)(nil)
	_ driver.ConsoleReader = (*Mock)(nil)

	_ driver.GCPResources        = (*Mock)(nil)
	_ driver.GCPInstanceSettings = (*Mock)(nil)
)

const (
	ipSegmentSize  = 256
	stateAvailable = "available"
	stateInUse     = "in-use"

	// GCE-only instance states: suspend/resume. A resumed instance passes
	// through "resuming" (not "pending") so instances.start still rejects a
	// SUSPENDED instance, as real GCE does.
	stateSuspending = "suspending"
	stateSuspended  = "suspended"
	stateResuming   = "resuming"
)

// gcpTransitions is the shared VM state machine plus GCE's suspend/resume
// edges.
func gcpTransitions() []statemachine.Transition {
	return append(driver.VMTransitions(),
		statemachine.Transition{From: driver.StateRunning, To: stateSuspending},
		statemachine.Transition{From: stateSuspending, To: stateSuspended},
		statemachine.Transition{From: stateSuspended, To: stateResuming},
		statemachine.Transition{From: stateResuming, To: driver.StateRunning},
		statemachine.Transition{From: stateSuspended, To: driver.StateStopping},
		statemachine.Transition{From: stateSuspended, To: driver.StateShuttingDown},
	)
}

type lifecycleTransition struct {
	intermediateState string
	finalState        string
	metricValues      []float64
	errVerb           string
	// idempotentStates are states where the operation is a no-op rather than
	// an error. Real GCE documents instances.start/instances.stop as
	// returning a completed zone operation (no error) when the instance is
	// already at the requested power state, rather than an invalid-state
	// error.
	idempotentStates []string
}

var (
	runningMetricValues = []float64{0.25, 1024.0, 512.0, 100.0, 50.0} //nolint:gochecknoglobals // package-level test fixtures
	zeroMetricValues    = []float64{0.0, 0.0, 0.0, 0.0, 0.0}          //nolint:gochecknoglobals // package-level test fixtures

	startTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StatePending,
		finalState:        driver.StateRunning,
		metricValues:      runningMetricValues,
		errVerb:           "start",
		idempotentStates:  []string{driver.StateRunning, driver.StatePending},
	}
	stopTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StateStopping,
		finalState:        driver.StateStopped,
		metricValues:      zeroMetricValues,
		errVerb:           "stop",
		idempotentStates:  []string{driver.StateStopped, driver.StateStopping},
	}
	rebootTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StateRestarting,
		finalState:        driver.StateRunning,
		metricValues:      runningMetricValues,
		errVerb:           "reboot",
	}
	suspendTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: stateSuspending,
		finalState:        stateSuspended,
		metricValues:      zeroMetricValues,
		errVerb:           "suspend",
	}
	resumeTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: stateResuming,
		finalState:        driver.StateRunning,
		metricValues:      runningMetricValues,
		errVerb:           "resume",
	}
	terminateTransition = lifecycleTransition{ //nolint:gochecknoglobals // package-level config
		intermediateState: driver.StateShuttingDown,
		finalState:        driver.StateTerminated,
		metricValues:      zeroMetricValues,
		errVerb:           "terminate",
	}
)

type instanceData struct {
	ID           string
	ImageID      string
	InstanceType string
	State        string
	PrivateIP    string
	PublicIP     string
	SubnetID     string
	VPCID        string
	NetworkID    string
	SubnetworkID string
	NetworkTags  []string
	// ServiceAccounts are emails, ServiceAccountScopes the OAuth scopes they get.
	ServiceAccounts      []string
	ServiceAccountScopes []string
	SecurityGroups       []string
	Tags                 map[string]string
	LaunchTime           string
	// engineBacked is true when a real config.ComputeEngine backs this
	// instance, so delete deprovisions it and console output is read from the
	// engine rather than synthesized.
	engineBacked bool
	// bootScript is what the engine ran at launch, to run it again after a
	// restore. Set only with an engine.
	bootScript string
	// LeasedIP is the subnet IP the instance holds under LeaseHolder, freed when
	// the instance goes.
	LeasedIP    string
	LeaseHolder string
}

type asgData struct {
	config   driver.AutoScalingGroup
	policies *memstore.Store[driver.ScalingPolicy] //clonegen:share
}

// Mock is an in-memory mock implementation of Google Compute Engine.
type Mock struct {
	// projectID finds the project a project number names.
	projectID func(number string) (string, bool)

	instances     *memstore.Store[*instanceData]
	asgs          *memstore.Store[*asgData]
	spotRequests  *memstore.Store[*driver.SpotInstanceRequest]
	templates     *memstore.Store[*driver.LaunchTemplate]
	volumes       *memstore.Store[*driver.VolumeInfo]
	snapshots     *memstore.Store[*driver.SnapshotInfo]
	images        *memstore.Store[*driver.ImageInfo]
	keyPairs      *memstore.Store[*driver.KeyPairInfo]
	migs          *memstore.Store[driver.GCPInstanceGroupManager]
	instTemplates *memstore.Store[driver.GCPInstanceTemplate]
	// templateUse serializes template deletes against the MIG writes that
	// reference templates, so a template in use is never deleted and a MIG
	// never names a deleted template. It is taken before the store locks.
	templateUse sync.Mutex

	// groupNames keeps a MIG stored exactly while its instance group name is
	// registered: every change of either holds the MIG's
	// key. It is taken before templateUse.
	groupNames idempotency.Keys
	// deviceNames serializes the attaches that take a default device name, so two
	// disks never get the same one. It is taken before the store locks.
	deviceNames   sync.Mutex
	nameMu        sync.Mutex
	instanceNames idempotency.Keys
	// projectSettings holds the per-project common instance metadata and
	// default network tier, keyed by project id.
	projectSettings *memstore.Store[*driver.GCPProjectSettings]
	sm              *statemachine.Machine
	opts            *config.Options
	ipCounter       atomic.Int64
	volCounter      atomic.Int64
	snapCounter     atomic.Int64
	imgCounter      atomic.Int64
	monitoring      mondriver.Monitoring
	// instanceGroups owns the names of the instance groups behind migs. Nil in a
	// compute mock used without a load balancer.
	instanceGroups InstanceGroupNames
	network        netdriver.GCPNetworkLookup
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func gcpMetricNames() []string {
	return []string{
		"instance/cpu/utilization",
		"instance/network/received_bytes_count",
		"instance/network/sent_bytes_count",
		"instance/disk/read_ops_count",
		"instance/disk/write_ops_count",
	}
}

// metricUnit is the Cloud Monitoring unit of a GCE instance metric.
// cpu/utilization is a fraction ("10^2.%"). The network counts are bytes and
// the disk counts are unit "1".
func metricUnit(name string) string {
	switch name {
	case "instance/cpu/utilization":
		return "10^2.%"
	case "instance/network/received_bytes_count", "instance/network/sent_bytes_count":
		return "By"
	default:
		return "1"
	}
}

// gcpZoneTagKey mirrors the wire layer's zone tag (server/gcp/compute
// instance_state.go keyZone): a GCE instance's launch zone is round-tripped
// through its tags because the driver Instance model has no zone field. The
// metric emitters read it so the gce_instance monitored resource carries a zone
// label (see metricDimensions).
const gcpZoneTagKey = "cloudemu:gcp:zone"

// metricDimensions builds the gce_instance monitored-resource labels stamped on
// every emitted metric datum: project_id and instance_id are always present,
// zone when the launch zone is known. Cloud Monitoring resource filters
// (resource.labels.zone=…, resource.labels.project_id=…) match on these, so all
// three must be emitted for a filtered timeSeries.list to return the series.
func metricDimensions(instanceID, zone, project string) map[string]string {
	dims := map[string]string{
		"instance_id": instanceID,
		"project_id":  project,
	}

	if zone != "" {
		dims["zone"] = zone
	}

	return dims
}

func (m *Mock) emitInstanceMetrics(ctx context.Context, instanceID, launchTime string, tags map[string]string) {
	if m.monitoring == nil {
		return
	}

	lt, err := time.Parse("2006-01-02T15:04:05Z", launchTime)
	if err != nil {
		lt = m.opts.Clock.Now()
	}

	metrics := gcpMetricNames()
	values := []float64{0.25, 1024.0, 512.0, 100.0, 50.0}
	dims := metricDimensions(instanceID, tags[gcpZoneTagKey], m.ownerOf(tags))

	var data []mondriver.MetricDatum

	// Backfill the 5 datapoints going backward from launch time so they land in
	// the recent past. Forward-dating would place them in the future, where a
	// metrics query ending at "now" filters them out.
	for i, metricName := range metrics {
		for j := 0; j < 5; j++ {
			ts := lt.Add(-time.Duration(j) * time.Minute)
			data = append(data, mondriver.MetricDatum{
				Namespace:  "compute.googleapis.com",
				MetricName: metricName,
				Value:      values[i],
				Unit:       metricUnit(metricName),
				Dimensions: dims,
				Timestamp:  ts,
			})
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

func (m *Mock) emitLifecycleMetrics(ctx context.Context, instanceID string, tags map[string]string, values []float64) {
	if m.monitoring == nil {
		return
	}

	metrics := gcpMetricNames()
	now := m.opts.Clock.Now()
	dims := metricDimensions(instanceID, tags[gcpZoneTagKey], m.ownerOf(tags))
	data := make([]mondriver.MetricDatum, len(metrics))

	for i, metricName := range metrics {
		data[i] = mondriver.MetricDatum{
			Namespace:  "compute.googleapis.com",
			MetricName: metricName,
			Value:      values[i],
			Unit:       metricUnit(metricName),
			Dimensions: dims,
			Timestamp:  now,
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// New creates a new GCE mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		instances:       memstore.New[*instanceData](),
		asgs:            memstore.New[*asgData](),
		spotRequests:    memstore.New[*driver.SpotInstanceRequest](),
		templates:       memstore.New[*driver.LaunchTemplate](),
		volumes:         memstore.New[*driver.VolumeInfo](),
		snapshots:       memstore.New[*driver.SnapshotInfo](),
		images:          memstore.New[*driver.ImageInfo](),
		keyPairs:        memstore.New[*driver.KeyPairInfo](),
		migs:            memstore.New[driver.GCPInstanceGroupManager](),
		instTemplates:   memstore.New[driver.GCPInstanceTemplate](),
		projectSettings: memstore.New[*driver.GCPProjectSettings](),
		sm:              statemachine.New(gcpTransitions()),
		opts:            opts,
	}
}

func (m *Mock) nextIP() string {
	n := m.ipCounter.Add(1)

	return fmt.Sprintf("10.128.%d.%d", n/ipSegmentSize, n%ipSegmentSize)
}

// toInstance returns a deep copy of d as a driver.Instance, with non-nil tag
// and security-group containers.
func toInstance(d *instanceData) driver.Instance {
	out := driver.Instance{
		ID: d.ID, ImageID: d.ImageID, InstanceType: d.InstanceType, State: d.State,
		PrivateIP: d.PrivateIP, PublicIP: d.PublicIP, SubnetID: d.SubnetID, VPCID: d.VPCID,
		NetworkID: d.NetworkID, SubnetworkID: d.SubnetworkID, NetworkTags: d.NetworkTags,
		ServiceAccounts: d.ServiceAccounts, ServiceAccountScopes: d.ServiceAccountScopes,
		SecurityGroups: d.SecurityGroups, Tags: d.Tags, LaunchTime: d.LaunchTime,
	}.Clone()

	if out.SecurityGroups == nil {
		out.SecurityGroups = []string{}
	}

	if out.Tags == nil {
		out.Tags = map[string]string{}
	}

	return out
}

//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
//cloudemu:operation compute
func (m *Mock) RunInstances(ctx context.Context, cfg driver.InstanceConfig, count int) ([]driver.Instance, error) {
	if err := m.checkLaunch(ctx, &cfg); err != nil {
		return nil, err
	}

	if count <= 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "count must be greater than 0")
	}

	// Bound the requested count so an oversized MaxCount can't drive an
	// unbounded slice allocation (real providers cap instances per call).
	const maxRunInstances = 1000
	if count > maxRunInstances {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "count %d exceeds the maximum of %d per call", count, maxRunInstances)
	}

	batchBase := ""

	if seedctx.InstanceNames(ctx) {
		cfg.Tags = withLabels(cfg.Tags)
		batchBase = m.seedInstanceTags(cfg.Tags)
	}

	if batchBase != "" || cfg.Tags[driver.GCPNameTag] != "" {
		release, err := m.reserveLaunchNames(ctx, cfg.Tags, count, batchBase)
		if err != nil {
			return nil, err
		}

		defer release()
	}

	return m.runInstances(ctx, &cfg, count, batchBase)
}

// checkLaunch checks the machine type and the labels of new instances. A machine
// type in Compute Engine's form must exist; a portable name is taken as it is.
func (m *Mock) checkLaunch(ctx context.Context, cfg *driver.InstanceConfig) error {
	if computeEngineMachineName(lastSegment(cfg.InstanceType)) {
		if err := m.CheckMachineTypeGCP(ctx, cfg.Tags[driver.GCPZoneTag], cfg.InstanceType); err != nil {
			return err
		}
	}

	return checkTagLabels(fieldResourceLabels, cfg.Tags)
}

func (m *Mock) seedInstanceTags(tags map[string]string) string {
	if !driver.KnownGCPZone(tags[driver.GCPZoneTag]) {
		tags[driver.GCPZoneTag] = m.defaultLaunchZone()
	}

	if driver.ValidateGCPResourceName(tags[driver.GCPNameTag]) == nil {
		return ""
	}

	if name := tags[portableNameTag]; driver.ValidateGCPResourceName(name) == nil {
		return name
	}

	return idgen.GenerateID("gce-")
}

func (m *Mock) runInstances(ctx context.Context, cfg *driver.InstanceConfig, count int, batchBase string) ([]driver.Instance, error) {
	at, err := m.resolveNetwork(ctx, cfg.Tags, cfg.NetworkID, cmp.Or(cfg.SubnetworkID, cfg.SubnetID), cfg.PrivateIP)
	if err != nil {
		return nil, err
	}

	results := make([]driver.Instance, 0, count)

	// created tracks the instances already fully provisioned in this batch, so a
	// mid-batch engine failure can roll them back rather than orphaning live
	// containers and half-tracked instances (real GCE launches the whole batch or
	// none of it).
	created := make([]*instanceData, 0, count)

	project := m.project(ctx)

	for i := 0; i < count; i++ {
		id := idgen.GCPID(project, "instances", idgen.GenerateID("gce-"))

		tags := launchTags(cfg.Tags, project, batchBase, i)

		sg := make([]string, len(cfg.SecurityGroups))
		copy(sg, cfg.SecurityGroups)

		// An instance in a subnetwork leases an IP of its range: the explicit
		// one for the first instance, the first free for the rest. Without a
		// subnetwork it takes a synthetic address.
		want := ""
		if i == 0 {
			want = at.IP
		}

		holder := leaseHolder(id, tags)

		leased, err := m.leaseIP(ctx, at.SubnetworkID, want, holder)
		if err != nil {
			m.rollbackInstances(ctx, created)

			return nil, err
		}

		privateIP := leased
		if privateIP == "" {
			privateIP = want
		}

		if privateIP == "" {
			privateIP = m.nextIP()
		}

		inst := &instanceData{
			ID: id, ImageID: cfg.ImageID, InstanceType: cfg.InstanceType,
			State: driver.StatePending, PrivateIP: privateIP,
			SecurityGroups: sg, Tags: tags,
			LaunchTime: m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
			LeasedIP:   leased, LeaseHolder: holder,
		}
		inst.setNetwork(cfg, at)

		// Back the instance with a real compute engine when one is configured.
		// The engine runs the startup-script (carried in cfg.UserData) as the
		// boot script and may surface a reachable IP that overrides the
		// synthetic private IP.
		if engine := m.opts.ComputeEngine; engine != nil {
			di := driver.Instance{ID: inst.ID, ImageID: inst.ImageID, PrivateIP: inst.PrivateIP}
			if err := computeengine.Provision(ctx, engine, &di, cfg); err != nil {
				m.release(ctx, inst.lease())
				m.rollbackInstances(ctx, created)

				return nil, err
			}

			inst.PrivateIP = di.PrivateIP
			inst.engineBacked = true
			inst.bootScript = cfg.UserData
		}

		// Settle to Running on the record BEFORE publishing it to the store, so a
		// concurrent reader (e.g. disks.list ranging DescribeInstances) never
		// observes an in-place field write on the stored pointer. The state machine
		// is keyed by id, independent of the record pointer.
		m.sm.SetState(id, driver.StatePending)
		_ = m.sm.Transition(id, driver.StateRunning)
		inst.State = driver.StateRunning

		m.instances.Set(id, inst)
		results = append(results, toInstance(inst))
		created = append(created, inst)
		m.emitInstanceMetrics(ctx, id, inst.LaunchTime, tags)
	}

	return results, nil
}

// rollbackInstances best-effort tears down instances already provisioned earlier
// in a RunInstances batch that then failed: each engine-backed instance is
// deprovisioned (so no live container remains) and every instance is dropped from
// the store and the state machine (so no half-tracked state remains).
func (m *Mock) rollbackInstances(ctx context.Context, created []*instanceData) {
	engine := m.opts.ComputeEngine

	for _, inst := range created {
		if inst.engineBacked {
			di := driver.Instance{ID: inst.ID}
			_ = computeengine.Deprovision(ctx, engine, &di)
		}

		m.instances.Delete(inst.ID)
		m.sm.Remove(inst.ID)
		m.release(ctx, inst.lease())
	}
}

// transitionInstances walks each instance through t. The state machine step
// and the record edit happen together under the store lock, so a concurrent
// writer (setLabels, another power action) never stores a copy taken in
// between. Metrics are sent after the lock is released.
func (m *Mock) transitionInstances(ctx context.Context, instanceIDs []string, t *lifecycleTransition) error {
	for _, id := range instanceIDs {
		var (
			labels map[string]string
			moved  bool
		)

		found, err := m.instances.Mutate(id, func(p **instanceData) error {
			var err error

			labels = (*p).Tags
			moved, err = m.moveState(*p, t)

			return err
		})
		if !found {
			return cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
		}

		if err != nil {
			return err
		}

		if moved {
			m.emitLifecycleMetrics(ctx, id, labels, t.metricValues)
		}
	}

	return nil
}

// moveState takes the instance through t and reports whether its state changed.
// The caller holds the store lock.
func (m *Mock) moveState(inst *instanceData, t *lifecycleTransition) (bool, error) {
	// Real GCE documents start/stop as idempotent on the target state: success
	// without a state change when already there.
	if isIdempotent(inst.State, t.idempotentStates) {
		return false, nil
	}

	if err := m.sm.Transition(inst.ID, t.intermediateState); err != nil {
		return false, cerrors.Newf(cerrors.FailedPrecondition, "cannot %s instance %q: %v", t.errVerb, inst.ID, err)
	}

	_ = m.sm.Transition(inst.ID, t.finalState)
	inst.State = t.finalState

	return true, nil
}

func isIdempotent(state string, idempotentStates []string) bool {
	for _, s := range idempotentStates {
		if state == s {
			return true
		}
	}

	return false
}

//
//cloudemu:operation compute
func (m *Mock) StartInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &startTransition)
}

//
//cloudemu:operation compute
func (m *Mock) StopInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &stopTransition)
}

//
//cloudemu:operation compute
func (m *Mock) RebootInstances(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &rebootTransition)
}

// SuspendInstancesGCP suspends RUNNING instances (RUNNING -> SUSPENDING ->
// SUSPENDED). Any other state is a FailedPrecondition. GCP-specific; reached via
// a type assertion from the GCE handler.
//
//cloudemu:operation compute
func (m *Mock) SuspendInstancesGCP(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &suspendTransition)
}

// ResumeInstancesGCP resumes SUSPENDED instances back to RUNNING. Any other
// state is a FailedPrecondition. GCP-specific; reached via a type assertion
// from the GCE handler.
//
//cloudemu:operation compute
func (m *Mock) ResumeInstancesGCP(ctx context.Context, instanceIDs []string) error {
	return m.transitionInstances(ctx, instanceIDs, &resumeTransition)
}

// SetDiskAutoDeleteGCP flips the autoDelete flag of the disk attached to
// instanceID, which instances.delete then honors, and the one in the disk list
// of the instance.
//
//cloudemu:operation compute
func (m *Mock) SetDiskAutoDeleteGCP(ctx context.Context, volumeID, instanceID string, autoDelete bool) error {
	var opErr error

	device, listed := m.listedDevice(ctx, instanceID, volumeID)

	found := m.volumes.Update(volumeID, func(old *driver.VolumeInfo) *driver.VolumeInfo {
		if old.State != stateInUse || old.AttachedTo != instanceID {
			opErr = cerrors.Newf(cerrors.FailedPrecondition, "disk %q is not attached to instance %q", volumeID, instanceID)
			return old
		}

		clone := *old
		clone.DeleteOnTermination = autoDelete

		return &clone
	})
	if !found && !listed {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	if opErr != nil || !listed {
		return opErr
	}

	return m.setListedAutoDelete(instanceID, device, autoDelete)
}

//
//cloudemu:operation compute
func (m *Mock) TerminateInstances(ctx context.Context, instanceIDs []string) error {
	if err := m.transitionInstances(ctx, instanceIDs, &terminateTransition); err != nil {
		return err
	}

	// A terminated instance frees its subnet IP.
	for _, id := range instanceIDs {
		m.dropLease(ctx, id)
	}

	// Tear down the real backing for any engine-backed instances. Every id is now
	// Terminated (transitionInstances verified they exist); this is best-effort so
	// one instance's Deprovision failure doesn't strand the rest with a live
	// backing and no API path to clean it up. The cleared flag is persisted back.
	var errs []error

	for _, id := range instanceIDs {
		if err := m.deprovisionBacking(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// deprovisionBacking tears down the real compute-engine backing for an
// engine-backed instance and clears its engineBacked flag through the store.
// It is a no-op for an unknown or non-engine-backed instance, so callers can
// invoke it for every id. The engine call runs without the store lock.
func (m *Mock) deprovisionBacking(ctx context.Context, id string) error {
	inst, ok := m.instances.Get(id)
	if !ok || !inst.engineBacked {
		return nil
	}

	di := driver.Instance{ID: inst.ID}
	if err := computeengine.Deprovision(ctx, m.opts.ComputeEngine, &di); err != nil {
		return err
	}

	m.instances.Update(id, func(cur *instanceData) *instanceData {
		cur.engineBacked = false

		return cur
	})

	return nil
}

// GetConsoleOutput returns the console output the configured compute engine
// captured for the instance's boot script. It returns a nil slice when the
// instance is not engine-backed (no real backing produced console output).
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

// RemoveInstance hard-deletes an instance, mirroring GCP's instances.delete
// (which removes the resource, unlike EC2 terminate which leaves a TERMINATED
// tombstone). GCP-specific; reached via a type assertion from the GCE handler.
//
//cloudemu:operation compute
func (m *Mock) RemoveInstance(ctx context.Context, instanceID string) error {
	inst, ok := m.instances.Get(instanceID)
	if ok && inst.Tags[driver.GCPDeletionProtectionTag] == tagTrue {
		return cerrors.Newf(cerrors.InvalidArgument, "The instance '%s' has deletionProtection field set to true,"+
			" please set it to false before performing this operation.", inst.Tags[driver.GCPNameTag])
	}

	return m.removeInstance(ctx, instanceID)
}

// removeInstance deletes an instance, a protected one too: deleting a project
// takes everything in it.
func (m *Mock) removeInstance(ctx context.Context, instanceID string) error {
	if !m.instances.Has(instanceID) {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	// Tear down the real backing before dropping the instance, so a hard delete
	// leaves no orphaned container behind.
	if err := m.deprovisionBacking(ctx, instanceID); err != nil {
		return err
	}

	// Honor GCP's autoDelete cascade: a disk attached with autoDelete=true is
	// deleted with the instance, one with autoDelete=false is detached and
	// survives (matching real instances.delete).
	m.settleInstanceDisks(instanceID)

	// Free the IP while the record still holds the name, then free the lease a
	// NIC move may have put on the record in between.
	m.dropLease(ctx, instanceID)

	var last ipLease

	m.instances.UpdateOrDelete(instanceID, func(inst *instanceData) (*instanceData, bool) {
		last = inst.lease()
		return inst, false
	})
	m.release(ctx, last)
	m.sm.Remove(instanceID)

	return nil
}

// settleInstanceDisks applies GCP's instance-delete disk cascade to every disk
// attached to instanceID: a disk with DeleteOnTermination=true (autoDelete) is
// DELETED, and one with DeleteOnTermination=false is returned to `available`
// with its attachment cleared. The decision and mutation happen under one store
// lock (UpdateOrDelete) so a concurrent DetachVolume that clears the attachment
// first is observed and the disk is not wrongly deleted.
func (m *Mock) settleInstanceDisks(instanceID string) {
	for _, volID := range m.volumes.Keys() {
		m.volumes.UpdateOrDelete(volID, func(v *driver.VolumeInfo) (*driver.VolumeInfo, bool) {
			if v.AttachedTo != instanceID {
				return v, true
			}

			if v.DeleteOnTermination {
				return v, false
			}

			cp := *v
			cp.State = stateAvailable
			cp.AttachedTo = ""
			cp.Device = ""
			cp.DeleteOnTermination = false

			return &cp, true
		})
	}
}

// MutateInstanceGCP applies a GCP-specific instance mutation used by the GCE
// wire handler for setLabels/setMetadata/setTags/setMachineType/attachDisk/
// detachDisk. Unlike ModifyInstance (which requires a stopped instance), these
// GCP verbs apply to running VMs. set entries are merged into the tag map,
// remove keys are deleted, and machineType replaces the instance type when
// non-empty. GCP-specific; reached via a type assertion from the GCE handler.
//
// The read-modify-write runs inside memstore.Store.Update (write-locked) and is
// copy-on-write, so a concurrent DescribeInstances (which ranges the tag map)
// never races with an in-place mutation.
//
//cloudemu:operation compute
func (m *Mock) MutateInstanceGCP(ctx context.Context, instanceID string, set map[string]string, remove []string, machineType string) error {
	if err := m.checkInstanceChange(ctx, instanceID, set, machineType); err != nil {
		return err
	}

	return m.editInstance(instanceID, func(inst *instanceData) error {
		tags := mergeTags(inst.Tags, set, remove)
		if err := checkMergedLabels(fieldLabels, set, tags); err != nil {
			return err
		}

		inst.Tags = tags

		if machineType != "" {
			inst.InstanceType = machineType
		}

		return nil
	})
}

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
			if m.visible(ctx, inst.Tags) {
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

// checkInstanceChange checks the labels and the machine type an instance is
// changed to.
func (m *Mock) checkInstanceChange(ctx context.Context, instanceID string, set map[string]string, machineType string) error {
	if computeEngineMachineName(lastSegment(machineType)) {
		zone := ""
		if inst, ok := m.instances.Get(instanceID); ok {
			zone = inst.Tags[driver.GCPZoneTag]
		}

		if err := m.CheckMachineTypeGCP(ctx, zone, machineType); err != nil {
			return err
		}
	}

	return checkTagLabels(fieldLabels, set)
}

// ModifyInstance modifies attributes of a stopped instance. The edit goes to
// a clone under the store lock, so a concurrent describe or snapshot never
// sees the label map change under it.
//
//cloudemu:operation compute
func (m *Mock) ModifyInstance(ctx context.Context, instanceID string, input driver.ModifyInstanceInput) error {
	if err := m.checkInstanceChange(ctx, instanceID, input.Tags, input.InstanceType); err != nil {
		return err
	}

	found, err := m.instances.Mutate(instanceID, func(p **instanceData) error {
		inst := *p
		if inst.State != driver.StateStopped {
			return cerrors.Newf(cerrors.FailedPrecondition, "instance %q must be stopped to modify", instanceID)
		}

		tags := mergeTags(inst.Tags, input.Tags, nil)
		if err := checkMergedLabels(fieldLabels, input.Tags, tags); err != nil {
			return err
		}

		if input.InstanceType != "" {
			inst.InstanceType = input.InstanceType
		}

		if len(input.Tags) > 0 {
			inst.Tags = tags
		}

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
	}

	return err
}

//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
//cloudemu:operation compute
func (m *Mock) CreateVolume(ctx context.Context, cfg driver.VolumeConfig) (*driver.VolumeInfo, error) {
	project := m.project(ctx)
	id := fmt.Sprintf("projects/%s/zones/%s/disks/disk-%d",
		project, m.opts.Region, m.volCounter.Add(1))

	// GCP's disks.insert default type when the caller names none is pd-standard
	// (not pd-ssd); a raw SDK/gcloud disk or a boot disk with no diskType reads
	// back pd-standard on real GCP.
	volType := cfg.VolumeType
	if volType == "" {
		volType = diskTypeStandard
	}

	// As in checkInitialDiskSize, a local SSD's size depends on the machine.
	if volType != diskTypeLocalSSD {
		if err := checkDiskSize("resource.sizeGb", volType, cfg.Size); err != nil {
			return nil, err
		}
	}

	if err := checkTagLabels(fieldResourceLabels, cfg.Tags); err != nil {
		return nil, err
	}

	vol := &driver.VolumeInfo{
		ID: id, Size: cfg.Size, VolumeType: volType, State: stateAvailable,
		AvailabilityZone: cfg.AvailabilityZone,
		CreatedAt:        m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:             stampProject(copyTags(cfg.Tags), project),
		IOPS:             cfg.IOPS,
		Throughput:       cfg.Throughput,
		Tier:             cfg.Tier,
		SourceImageID:    m.sourceImageID(ctx, cfg.Tags[driver.GCPDiskSourceImageTag]),
		SourceSnapshotID: m.sourceSnapshotID(ctx, cfg.Tags[driver.GCPDiskSourceSnapshotTag]),
	}
	m.volumes.Set(id, vol)

	result := *vol

	return &result, nil
}

//
//cloudemu:operation compute
func (m *Mock) DeleteVolume(_ context.Context, id string) error {
	var used *driver.VolumeInfo

	found := m.volumes.UpdateOrDelete(id, func(vol *driver.VolumeInfo) (*driver.VolumeInfo, bool) {
		if vol.State == stateInUse {
			used = vol
		}

		return vol, used != nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", id)
	}

	if used != nil {
		return m.diskInUse(used)
	}

	return nil
}

// diskInUse is the refusal to delete an attached disk. It names the instance
// when that still exists.
func (m *Mock) diskInUse(vol *driver.VolumeInfo) error {
	inst, ok := m.instances.Get(vol.AttachedTo)
	if !ok {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, netdriver.GCPReasonResourceInUse, "disk %q is attached", vol.ID)
	}

	return netdriver.GCPInUse{
		Kind:     "disk",
		Resource: "projects/" + m.ownerOf(vol.Tags) + "/zones/" + vol.AvailabilityZone + "/disks/" + vol.Tags[driver.GCPDiskNameTag],
		User: "projects/" + m.ownerOf(inst.Tags) + "/zones/" + inst.Tags[driver.GCPZoneTag] +
			"/instances/" + inst.Tags[driver.GCPNameTag],
	}.Refusal("")
}

func (m *Mock) DescribeVolumes(ctx context.Context, ids []string) ([]driver.VolumeInfo, error) {
	return describeScoped(ctx, m, m.volumes, ids, func(v *driver.VolumeInfo) map[string]string { return v.Tags }), nil
}

// ResizeVolumeGCP grows the disk to sizeGb. A disk never shrinks.
//
//cloudemu:operation compute
func (m *Mock) ResizeVolumeGCP(_ context.Context, volumeID string, sizeGb int) error {
	var opErr error

	if !m.volumes.Update(volumeID, func(old *driver.VolumeInfo) *driver.VolumeInfo {
		if err := checkDiskSize("sizeGb", old.VolumeType, sizeGb); err != nil {
			opErr = err
			return old
		}

		if sizeGb < old.Size {
			opErr = cerrors.New(cerrors.InvalidArgument, "disk size cannot be reduced")
			return old
		}

		clone := *old
		clone.Size = sizeGb

		return &clone
	}) {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return opErr
}

//
//cloudemu:operation compute
func (m *Mock) AttachVolume(ctx context.Context, volumeID, instanceID, device string) error {
	return m.AttachDiskGCP(ctx, instanceID, volumeID, device, false)
}

// AttachDiskGCP attaches an existing disk to an instance, flipping the driver
// volume to in-use and recording the attachment-scoped auto-delete flag
// (GCP autoDelete ⟷ VolumeInfo.DeleteOnTermination). It is the single attach
// path the GCE wire handler drives for instances.insert boot/data disks and for
// instances.attachDisk, so a disk's driver state and the instance's disks[] view
// never diverge. GCP-specific; reached via a type assertion from the GCE handler.
// The read-modify-write runs inside memstore.Store.Update (write-locked) and is
// copy-on-write, so a concurrent DescribeVolumes never races the mutation.
//
// An empty device gets the default name.
//
//cloudemu:operation compute
func (m *Mock) AttachDiskGCP(_ context.Context, instanceID, volumeID, device string, autoDelete bool) error {
	var opErr error

	if device == "" {
		m.deviceNames.Lock()
		defer m.deviceNames.Unlock()

		device = m.defaultDevice(instanceID)
	}

	found := m.volumes.Update(volumeID, func(old *driver.VolumeInfo) *driver.VolumeInfo {
		if old.State == stateInUse {
			opErr = cerrors.NewReasonf(cerrors.FailedPrecondition, netdriver.GCPReasonResourceInUse, "disk %q already attached", volumeID)
			return old
		}

		inst, ok := m.instances.Get(instanceID)
		if !ok {
			opErr = cerrors.Newf(cerrors.NotFound, "instance %q not found", instanceID)
			return old
		}

		if zone, at := inst.Tags[driver.GCPZoneTag], old.AvailabilityZone; driver.KnownGCPZone(zone) &&
			driver.KnownGCPZone(at) && zone != at {
			opErr = invalidField("resource.source", old.ID, "The disk must be in the same zone as the instance.")
			return old
		}

		clone := *old
		clone.State = stateInUse
		clone.AttachedTo = instanceID
		clone.Device = device
		clone.DeleteOnTermination = autoDelete

		return &clone
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return opErr
}

// defaultDevice returns the name of the next disk of an instance. The disks an
// instance was created with are attached in the order of its list.
func (m *Mock) defaultDevice(instanceID string) string {
	inst, ok := m.instances.Get(instanceID)
	if !ok {
		return ""
	}

	used := map[string]bool{}

	for _, v := range m.volumes.All() {
		if v.State == stateInUse && v.AttachedTo == instanceID {
			used[v.Device] = true
		}
	}

	listed, next := driver.GCPDisksOf(inst.Tags), len(used)
	device := driver.GCPDeviceName(next < len(listed) && listed[next].Boot, inst.Tags[driver.GCPNameTag], next)

	for used[device] {
		next++
		device = driver.GCPDeviceName(false, "", next)
	}

	return device
}

// DetachVolume detaches a persistent disk. instanceID/device are accepted for
// driver-interface parity with AWS; GCP detaches by disk id alone.
//
//cloudemu:operation compute
func (m *Mock) DetachVolume(_ context.Context, volumeID, _, _ string) error {
	var opErr error

	found := m.volumes.Update(volumeID, func(old *driver.VolumeInfo) *driver.VolumeInfo {
		if old.State != stateInUse {
			opErr = cerrors.Newf(cerrors.FailedPrecondition, "disk %q is not attached", volumeID)
			return old
		}

		clone := *old
		clone.State = stateAvailable
		clone.AttachedTo = ""
		clone.Device = ""
		clone.DeleteOnTermination = false

		return &clone
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "disk %q not found", volumeID)
	}

	return opErr
}

//
//cloudemu:operation compute
func (m *Mock) CreateSnapshot(ctx context.Context, cfg driver.SnapshotConfig) (*driver.SnapshotInfo, error) {
	vol, ok := m.volumes.Get(cfg.VolumeID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "disk %q not found", cfg.VolumeID)
	}

	if name, named := cfg.Tags[driver.GCPSnapshotNameTag]; named {
		if err := driver.ValidateGCPResourceName(name); err != nil {
			return nil, err
		}
	}

	if err := checkTagLabels(fieldResourceLabels, cfg.Tags); err != nil {
		return nil, err
	}

	project := m.project(ctx)
	id := fmt.Sprintf("projects/%s/global/snapshots/snap-%d",
		project, m.snapCounter.Add(1))

	snap := &driver.SnapshotInfo{
		ID: id, VolumeID: cfg.VolumeID, State: "completed", Description: cfg.Description,
		Size: vol.Size, CreatedAt: m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags: stampProject(copyTags(cfg.Tags), project),
	}
	m.snapshots.Set(id, snap)

	result := *snap

	return &result, nil
}

//
//cloudemu:operation compute
func (m *Mock) DeleteSnapshot(_ context.Context, id string) error {
	if !m.snapshots.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "snapshot %q not found", id)
	}

	return nil
}

func (m *Mock) DescribeSnapshots(ctx context.Context, ids []string) ([]driver.SnapshotInfo, error) {
	return describeScoped(ctx, m, m.snapshots, ids, func(v *driver.SnapshotInfo) map[string]string { return v.Tags }), nil
}

// SetVolumeLabelsGCP replaces a disk's user labels: set entries are written and
// remove keys deleted on the disk's tag map (internal cloudemu tags are left
// untouched; the wire layer only passes user labels). GCP-specific; reached via
// a type assertion from the GCE wire handler for disks.setLabels.
//
//cloudemu:operation compute
func (m *Mock) SetVolumeLabelsGCP(_ context.Context, volumeID string, set map[string]string, remove []string) error {
	if err := checkLabels(fieldLabels, set); err != nil {
		return err
	}

	return setStoreLabels(m.volumes, volumeID, func(v *driver.VolumeInfo) *map[string]string { return &v.Tags },
		set, remove, "disk")
}

// SetImageLabelsGCP replaces an image's user labels. GCP-specific; reached via a
// type assertion from the GCE wire handler for images.setLabels.
//
//cloudemu:operation compute
func (m *Mock) SetImageLabelsGCP(_ context.Context, imageID string, set map[string]string, remove []string) error {
	if err := checkLabels(fieldLabels, set); err != nil {
		return err
	}

	return setStoreLabels(m.images, imageID, func(v *driver.ImageInfo) *map[string]string { return &v.Tags },
		set, remove, "image")
}

// SetSnapshotLabelsGCP replaces a snapshot's user labels. GCP-specific; reached
// via a type assertion from the GCE wire handler for snapshots.setLabels.
//
//cloudemu:operation compute
func (m *Mock) SetSnapshotLabelsGCP(_ context.Context, snapshotID string, set map[string]string, remove []string) error {
	if err := checkLabels(fieldLabels, set); err != nil {
		return err
	}

	return setStoreLabels(m.snapshots, snapshotID, func(v *driver.SnapshotInfo) *map[string]string { return &v.Tags },
		set, remove, "snapshot")
}

// setStoreLabels replaces the user labels on the store record identified by id:
// set entries are written and remove keys deleted on the tag map returned by
// tagsPtr. Returns NotFound (kind names the resource) when no record matches.
//
// The read-modify-write runs inside memstore.Store.Update (write-locked) and is
// copy-on-write: it clones the record and installs a fresh tag map, so a
// concurrent reader holding the previous pointer never observes an in-place map
// mutation (which would trip Go's concurrent map access under go test -race).
func setStoreLabels[T any](
	store *memstore.Store[*T], id string, tagsPtr func(*T) *map[string]string,
	set map[string]string, remove []string, kind string,
) error {
	found, err := store.Mutate(id, func(p **T) error {
		clone := **p
		tp := tagsPtr(&clone)
		tags := mergeTags(*tp, set, remove)

		if err := checkMergedLabels(fieldLabels, set, tags); err != nil {
			return err
		}

		*tp = tags
		*p = &clone

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, id)
	}

	return err
}

// mergeTags returns a NEW map: a copy of src with set entries written and remove
// keys deleted. src is never mutated (copy-on-write), so a reader still holding
// it is unaffected. The result is always non-nil.
func mergeTags(src, set map[string]string, remove []string) map[string]string {
	// src and set originate from caller-supplied labels. Guard the raw source
	// length: no runtime arithmetic on a request-derived value, so nothing for an
	// overflow check to flag, and the guard bounds the allocation. The map still
	// grows to hold every key, including those from set; this only sizes the hint.
	const maxTagCap = 10000

	capHint := len(src)
	if capHint > maxTagCap {
		capHint = maxTagCap
	}

	out := make(map[string]string, capHint)

	for k, v := range src {
		out[k] = v
	}

	for k, v := range set {
		out[k] = v
	}

	for _, k := range remove {
		delete(out, k)
	}

	return out
}

//
//nolint:gocritic // hugeParam: cfg mirrors the driver-interface signature.
//cloudemu:operation compute
func (m *Mock) CreateImage(ctx context.Context, cfg driver.ImageConfig) (*driver.ImageInfo, error) {
	// GCP images are created from a disk, snapshot, or import, not from a
	// source instance. An empty InstanceID is one of those source-based paths,
	// so only validate when a specific instance was named (the EC2-style path).
	if cfg.InstanceID != "" {
		if _, ok := m.instances.Get(cfg.InstanceID); !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", cfg.InstanceID)
		}
	}

	if err := checkTagLabels(fieldResourceLabels, cfg.Tags); err != nil {
		return nil, err
	}

	project := m.project(ctx)
	id := fmt.Sprintf("projects/%s/global/images/img-%d",
		project, m.imgCounter.Add(1))

	img := &driver.ImageInfo{
		ID: id, Name: cfg.Name, State: stateAvailable, Description: cfg.Description,
		CreatedAt: m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:      stampProject(copyTags(cfg.Tags), project),

		SourceDiskID: m.sourceDiskID(ctx, cfg.Tags[driver.GCPImageSourceDiskTag]),
	}
	img.Tags[driver.GCPImageSourceTypeTag] = driver.GCPImageSourceTypeRaw
	m.images.Set(id, img)

	result := *img

	return &result, nil
}

//
//cloudemu:operation compute
func (m *Mock) DeregisterImage(_ context.Context, id string) error {
	if !m.images.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "image %q not found", id)
	}

	return nil
}

func (m *Mock) DescribeImages(ctx context.Context, ids []string) ([]driver.ImageInfo, error) {
	return describeScoped(ctx, m, m.images, ids, func(v *driver.ImageInfo) map[string]string { return v.Tags }), nil
}

// CreateKeyPair creates a new key pair.
func (m *Mock) CreateKeyPair(_ context.Context, cfg driver.KeyPairConfig) (*driver.KeyPairInfo, error) {
	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "key pair name must not be empty")
	}

	if _, ok := m.keyPairs.Get(cfg.Name); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "key pair %q already exists", cfg.Name)
	}

	keyType := cfg.KeyType
	if keyType == "" {
		keyType = "rsa"
	}

	kp := &driver.KeyPairInfo{
		ID:          idgen.GCPID(m.opts.ProjectID, "sshKeys", cfg.Name),
		Name:        cfg.Name,
		Fingerprint: "fp-" + cfg.Name,
		KeyType:     keyType,
		PublicKey:   "mock-public-key-" + cfg.Name,
		PrivateKey:  "mock-private-key-" + cfg.Name,
		CreatedAt:   m.opts.Clock.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Tags:        copyTags(cfg.Tags),
	}

	m.keyPairs.Set(cfg.Name, kp)

	result := *kp

	return &result, nil
}

// DeleteKeyPair deletes a key pair by name.
func (m *Mock) DeleteKeyPair(_ context.Context, name string) error {
	if !m.keyPairs.Delete(name) {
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
		if kp, ok := m.keyPairs.Get(name); ok {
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
