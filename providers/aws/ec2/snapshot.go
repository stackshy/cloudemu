package ec2

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/compute/computeengine"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// ec2Snapshot is the full serialized state of the EC2 mock. Instances carry an
// exported form (the stored instanceData has unexported fields and a mutex that
// json.Marshal cannot see); the driver-typed stores round-trip through the
// generic memstore helper. In-flight settle overlays and the sync primitives are
// intentionally not serialized. A restored instance reports its stored state
// immediately.
type ec2Snapshot struct {
	Instances         map[string]*instanceSnapshot `json:"instances,omitempty"`
	Volumes           memstore.Frozen              `json:"volumes,omitzero"`
	Snapshots         memstore.Frozen              `json:"snapshots,omitzero"`
	Images            memstore.Frozen              `json:"images,omitzero"`
	KeyPairs          memstore.Frozen              `json:"keyPairs,omitzero"`
	SpotRequests      memstore.Frozen              `json:"spotRequests,omitzero"`
	Templates         memstore.Frozen              `json:"templates,omitzero"`
	TemplateVersions  memstore.Frozen              `json:"templateVersions,omitzero"`
	PlacementGroups   memstore.Frozen              `json:"placementGroups,omitzero"`
	ProfileAssocs     memstore.Frozen              `json:"iamProfileAssociations,omitzero"`
	ASGs              map[string]*asgSnapshot      `json:"asgs,omitempty"`
	ManagedVisibility string                       `json:"managedVisibility,omitempty"`
	ClientTokens      map[string][]string          `json:"clientTokens,omitempty"`
	ClientTokenParams map[string]string            `json:"clientTokenParams,omitempty"`
	SubnetIPCounters  map[string]int               `json:"subnetIpCounters,omitempty"`
	Counters          countersSnapshot             `json:"counters"`
	ReservedInstances riSnapshot                   `json:"reservedInstances,omitzero"`
}

type countersSnapshot struct {
	IP   int64 `json:"ip,omitempty"`
	Vol  int64 `json:"vol,omitempty"`
	Snap int64 `json:"snap,omitempty"`
	AMI  int64 `json:"ami,omitempty"`
	Key  int64 `json:"key,omitempty"`
	PG   int64 `json:"pg,omitempty"`
}

// instanceSnapshot mirrors instanceData, promoting its meaningful unexported
// fields to exported ones so they survive JSON. The mutex and the transient
// settle window are deliberately excluded.
type instanceSnapshot struct {
	ID                    string                     `json:"id"`
	ImageID               string                     `json:"imageId,omitempty"`
	InstanceType          string                     `json:"instanceType,omitempty"`
	State                 string                     `json:"state,omitempty"`
	PrivateIP             string                     `json:"privateIp,omitempty"`
	PublicIP              string                     `json:"publicIp,omitempty"`
	SubnetID              string                     `json:"subnetId,omitempty"`
	VPCID                 string                     `json:"vpcId,omitempty"`
	SecurityGroups        []string                   `json:"securityGroups,omitempty"`
	Tags                  map[string]string          `json:"tags,omitempty"`
	LaunchTime            string                     `json:"launchTime,omitempty"`
	Operator              *operatorData              `json:"operator,omitempty"`
	EngineBacked          bool                       `json:"engineBacked,omitempty"`
	DisableAPITermination bool                       `json:"disableApiTermination,omitempty"`
	DisableAPIStop        bool                       `json:"disableApiStop,omitempty"`
	ShutdownBehavior      string                     `json:"shutdownBehavior,omitempty"`
	SourceDestCheck       bool                       `json:"sourceDestCheck,omitempty"`
	UserData              string                     `json:"userData,omitempty"`
	EBSOptimized          bool                       `json:"ebsOptimized,omitempty"`
	ReservationID         string                     `json:"reservationId,omitempty"`
	KeyName               string                     `json:"keyName,omitempty"`
	Monitoring            string                     `json:"monitoring,omitempty"`
	MetadataOptions       driver.MetadataOptions     `json:"metadataOptions,omitempty"`
	IamInstanceProfile    *driver.IamInstanceProfile `json:"iamInstanceProfile,omitempty"`
}

type asgSnapshot struct {
	Config   driver.AutoScalingGroup `json:"config"`
	Policies memstore.Frozen         `json:"policies,omitzero"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused. EC2 holds no bulk
// object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := ec2Snapshot{Instances: m.snapshotInstances()}

	snap.ReservedInstances = m.reservedInstances.freeze()
	snap.ASGs = m.snapshotASGs()
	m.snapshotStores(&snap)

	m.mu.RLock()
	snap.ManagedVisibility = m.managedResourceVisibility
	snap.ClientTokens, _ = memstore.CloneTree(m.clientTokens).(map[string][]string)
	snap.ClientTokenParams = maps.Clone(m.clientTokenParams)
	snap.SubnetIPCounters = maps.Clone(m.subnetIPCounters)
	m.mu.RUnlock()

	snap.Counters = countersSnapshot{
		IP: m.ipCounter.Load(), Vol: m.volCounter.Load(), Snap: m.snapCounter.Load(),
		AMI: m.amiCounter.Load(), Key: m.keyCounter.Load(), PG: m.pgCounter.Load(),
	}

	return snapshot.Value(snap), nil
}

// snapshotInstances promotes each stored instanceData to its exported snapshot
// form.
//
//nolint:dupl // inverse field map of restoreInstances; mirrored lists are inherent.
func (m *Mock) snapshotInstances() map[string]*instanceSnapshot {
	out := make(map[string]*instanceSnapshot, m.instances.Len())

	for id, d := range m.instances.All() {
		out[id] = &instanceSnapshot{
			ID: d.ID, ImageID: d.ImageID, InstanceType: d.InstanceType, State: d.State,
			PrivateIP: d.PrivateIP, PublicIP: d.PublicIP, SubnetID: d.SubnetID, VPCID: d.VPCID,
			SecurityGroups: d.SecurityGroups, Tags: d.Tags, LaunchTime: d.LaunchTime, Operator: d.Operator,
			EngineBacked: d.engineBacked, DisableAPITermination: d.disableAPITermination,
			DisableAPIStop: d.disableAPIStop, ShutdownBehavior: d.shutdownBehavior,
			SourceDestCheck: d.sourceDestCheck, UserData: d.userData, EBSOptimized: d.ebsOptimized,
			ReservationID: d.reservationID, KeyName: d.keyName, Monitoring: d.monitoring,
			MetadataOptions: d.metadataOptions, IamInstanceProfile: d.iamInstanceProfile,
		}
	}

	return out
}

func (m *Mock) snapshotStores(snap *ec2Snapshot) {
	snap.Volumes = m.volumes.Freeze()
	snap.Snapshots = m.snapshots.Freeze()
	snap.Images = m.images.Freeze()
	snap.KeyPairs = m.keyPairs.Freeze()
	snap.SpotRequests = m.spotRequests.Freeze()
	snap.Templates = m.templates.Freeze()
	snap.TemplateVersions = m.templateVersions.Freeze()
	snap.PlacementGroups = m.placementGroups.Freeze()
	snap.ProfileAssocs = m.iamProfileAssociations.Freeze()
}

func (m *Mock) snapshotASGs() map[string]*asgSnapshot {
	if m.asgs.Len() == 0 {
		return nil
	}

	out := make(map[string]*asgSnapshot, m.asgs.Len())

	for name, a := range m.asgs.All() {
		out[name] = &asgSnapshot{Config: a.config, Policies: a.policies.Freeze()}
	}

	return out
}

// Restore rebuilds the mock's state under the original identities: instance ids
// (and their id-string cross-references, e.g. security groups) are preserved,
// and each restored instance is re-registered with the state machine.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap ec2Snapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("ec2: parse snapshot: %w", err)
	}

	if err := m.reservedInstances.thaw(&snap.ReservedInstances); err != nil {
		return err
	}

	m.restoreInstances(snap.Instances)

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	if err := m.restoreASGs(snap.ASGs); err != nil {
		return err
	}

	m.restoreScalarState(&snap)

	c := snap.Counters
	m.ipCounter.Store(c.IP)
	m.volCounter.Store(c.Vol)
	m.snapCounter.Store(c.Snap)
	m.amiCounter.Store(c.AMI)
	m.keyCounter.Store(c.Key)
	m.pgCounter.Store(c.PG)

	return nil
}

// restoreScalarState reinstates the mu-guarded scalar/map fields from the
// snapshot, leaving unset ones at their New() defaults.
func (m *Mock) restoreScalarState(snap *ec2Snapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if snap.ManagedVisibility != "" {
		m.managedResourceVisibility = snap.ManagedVisibility
	}

	if snap.ClientTokens != nil {
		m.clientTokens = snap.ClientTokens
	}

	if snap.ClientTokenParams != nil {
		m.clientTokenParams = snap.ClientTokenParams
	}

	if snap.SubnetIPCounters != nil {
		m.subnetIPCounters = snap.SubnetIPCounters
	}
}

// restoreInstances reinstates each instance under its original id and
// re-registers it with the state machine.
//
//nolint:dupl // inverse field map of snapshotInstances; mirrored lists are inherent.
func (m *Mock) restoreInstances(instances map[string]*instanceSnapshot) {
	for id, s := range instances {
		m.instances.Set(id, &instanceData{
			ID: s.ID, ImageID: s.ImageID, InstanceType: s.InstanceType, State: s.State,
			PrivateIP: s.PrivateIP, PublicIP: s.PublicIP, SubnetID: s.SubnetID, VPCID: s.VPCID,
			SecurityGroups: s.SecurityGroups, Tags: s.Tags, LaunchTime: s.LaunchTime, Operator: s.Operator,
			engineBacked: s.EngineBacked, disableAPITermination: s.DisableAPITermination,
			disableAPIStop: s.DisableAPIStop, shutdownBehavior: s.ShutdownBehavior,
			sourceDestCheck: s.SourceDestCheck, userData: s.UserData, ebsOptimized: s.EBSOptimized,
			reservationID: s.ReservationID, keyName: s.KeyName, monitoring: s.Monitoring,
			metadataOptions: s.MetadataOptions, iamInstanceProfile: s.IamInstanceProfile,
		})
		// Re-register with the state machine so lifecycle transitions
		// (Start/Stop/Terminate) validate against the restored state.
		m.sm.SetState(id, s.State)
	}
}

func (m *Mock) restoreStores(snap *ec2Snapshot) error {
	loads := []struct {
		src memstore.Frozen
		fn  func(memstore.Frozen) error
	}{
		{snap.Volumes, m.volumes.Thaw},
		{snap.Snapshots, m.snapshots.Thaw},
		{snap.Images, m.images.Thaw},
		{snap.KeyPairs, m.keyPairs.Thaw},
		{snap.SpotRequests, m.spotRequests.Thaw},
		{snap.Templates, m.templates.Thaw},
		{snap.TemplateVersions, m.templateVersions.Thaw},
		{snap.PlacementGroups, m.placementGroups.Thaw},
		{snap.ProfileAssocs, m.iamProfileAssociations.Thaw},
	}

	for _, l := range loads {
		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("ec2: restore store: %w", err)
		}
	}

	return nil
}

func (m *Mock) restoreASGs(asgs map[string]*asgSnapshot) error {
	for name, a := range asgs {
		ad := &asgData{config: a.Config, policies: memstore.New[driver.ScalingPolicy]()}
		if err := ad.policies.Thaw(a.Policies); err != nil {
			return fmt.Errorf("ec2: restore asg policies: %w", err)
		}

		m.asgs.Set(name, ad)
	}

	return nil
}

// ReconcileEngines starts every engine-backed instance again with its user data.
// Stopping an instance leaves its backing alone, so a stopped one gets one too.
func (m *Mock) ReconcileEngines(ctx context.Context) error {
	if m.opts.ComputeEngine == nil {
		return nil
	}

	return reconcile.Each("instance", m.instances.Keys(), func(id string) error {
		inst, ok := m.instances.Get(id)
		if !ok || !inst.engineBacked {
			return nil
		}

		di := driver.Instance{ID: id, PrivateIP: inst.PrivateIP}
		if err := computeengine.Provision(ctx, m.opts.ComputeEngine, &di, &driver.InstanceConfig{
			ImageID: inst.ImageID, UserData: inst.userData,
		}); err != nil {
			return err
		}

		kept := false
		_, _ = m.instances.Mutate(id, func(p **instanceData) error {
			if kept = (*p).State != driver.StateTerminated; kept {
				(*p).PrivateIP = di.PrivateIP
			}

			return nil
		})

		if kept {
			return nil
		}

		// Terminated meanwhile: nobody would remove this backing.
		return computeengine.Deprovision(ctx, m.opts.ComputeEngine, &di)
	})
}
