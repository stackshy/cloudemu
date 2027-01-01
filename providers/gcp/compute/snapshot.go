package compute

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/reconcile"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/compute/computeengine"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// gceSnapshot is the full serialized state of the GCE mock. Instances carry an
// exported form (the stored instanceData has an unexported engineBacked flag);
// the driver-typed stores round-trip through the generic memstore helper. The
// state machine is rebuilt from each restored instance's stored state.
type gceSnapshot struct {
	Instances     map[string]*instanceSnapshot `json:"instances,omitempty"`
	SpotRequests  memstore.Frozen              `json:"spotRequests,omitzero"`
	Templates     memstore.Frozen              `json:"templates,omitzero"`
	Volumes       memstore.Frozen              `json:"volumes,omitzero"`
	Snapshots     memstore.Frozen              `json:"snapshots,omitzero"`
	Images        memstore.Frozen              `json:"images,omitzero"`
	KeyPairs      memstore.Frozen              `json:"keyPairs,omitzero"`
	Migs          memstore.Frozen              `json:"migs,omitzero"`
	InstTemplates memstore.Frozen              `json:"instanceTemplates,omitzero"`
	ProjectConfig memstore.Frozen              `json:"projectSettings,omitzero"`
	ASGs          map[string]*asgSnapshot      `json:"asgs,omitempty"`
	Counters      countersSnapshot             `json:"counters"`
}

type countersSnapshot struct {
	IP   int64 `json:"ip,omitempty"`
	Vol  int64 `json:"vol,omitempty"`
	Snap int64 `json:"snap,omitempty"`
	Img  int64 `json:"img,omitempty"`
}

// instanceSnapshot mirrors instanceData, promoting its one unexported field
// (engineBacked) to an exported one so it survives JSON.
type instanceSnapshot struct {
	ID             string            `json:"id"`
	ImageID        string            `json:"imageId,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	State          string            `json:"state,omitempty"`
	PrivateIP      string            `json:"privateIp,omitempty"`
	PublicIP       string            `json:"publicIp,omitempty"`
	SubnetID       string            `json:"subnetId,omitempty"`
	VPCID          string            `json:"vpcId,omitempty"`
	NetworkID      string            `json:"networkId,omitempty"`
	SubnetworkID   string            `json:"subnetworkId,omitempty"`
	NetworkTags    []string          `json:"networkTags,omitempty"`
	Accounts       []string          `json:"serviceAccounts,omitempty"`
	AccountScopes  []string          `json:"serviceAccountScopes,omitempty"`
	SecurityGroups []string          `json:"securityGroups,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
	LaunchTime     string            `json:"launchTime,omitempty"`
	EngineBacked   bool              `json:"engineBacked,omitempty"`
	BootScript     string            `json:"bootScript,omitempty"`
	LeasedIP       string            `json:"leasedIp,omitempty"`
	LeaseHolder    string            `json:"leaseHolder,omitempty"`
}

type asgSnapshot struct {
	Config   driver.AutoScalingGroup `json:"config"`
	Policies memstore.Frozen         `json:"policies,omitzero"`
}

// Snapshot captures the mock's entire state as JSON. IncludeBodies is unused:
// GCE holds no bulk object bodies.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	snap := gceSnapshot{Instances: m.snapshotInstances()}

	m.snapshotStores(&snap)

	snap.ASGs = m.snapshotASGs()
	snap.Counters = countersSnapshot{
		IP: m.ipCounter.Load(), Vol: m.volCounter.Load(),
		Snap: m.snapCounter.Load(), Img: m.imgCounter.Load(),
	}

	return snapshot.Value(snap), nil
}

func (m *Mock) snapshotInstances() map[string]*instanceSnapshot {
	out := make(map[string]*instanceSnapshot, m.instances.Len())

	for id, d := range m.instances.All() {
		out[id] = &instanceSnapshot{
			ID: d.ID, ImageID: d.ImageID, InstanceType: d.InstanceType, State: d.State,
			PrivateIP: d.PrivateIP, PublicIP: d.PublicIP, SubnetID: d.SubnetID, VPCID: d.VPCID,
			NetworkID: d.NetworkID, SubnetworkID: d.SubnetworkID, NetworkTags: d.NetworkTags,
			Accounts: d.ServiceAccounts, AccountScopes: d.ServiceAccountScopes,
			SecurityGroups: d.SecurityGroups, Tags: d.Tags, LaunchTime: d.LaunchTime,
			EngineBacked: d.engineBacked, BootScript: d.bootScript, LeasedIP: d.LeasedIP, LeaseHolder: d.LeaseHolder,
		}
	}

	return out
}

func (m *Mock) snapshotStores(snap *gceSnapshot) {
	snap.SpotRequests = m.spotRequests.Freeze()
	snap.Templates = m.templates.Freeze()
	snap.Volumes = m.volumes.Freeze()
	snap.Snapshots = m.snapshots.Freeze()
	snap.Images = m.images.Freeze()
	snap.KeyPairs = m.keyPairs.Freeze()
	snap.Migs = m.migs.Freeze()
	snap.InstTemplates = m.instTemplates.Freeze()
	snap.ProjectConfig = m.projectSettings.Freeze()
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
// and each restored instance is re-registered with the state machine at its
// stored state.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap gceSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("gce: parse snapshot: %w", err)
	}

	m.restoreInstances(snap.Instances)

	if err := m.restoreStores(&snap); err != nil {
		return err
	}

	if err := m.restoreASGs(snap.ASGs); err != nil {
		return err
	}

	c := snap.Counters
	m.ipCounter.Store(c.IP)
	m.volCounter.Store(c.Vol)
	m.snapCounter.Store(c.Snap)
	m.imgCounter.Store(c.Img)

	return nil
}

func (m *Mock) restoreInstances(instances map[string]*instanceSnapshot) {
	for id, s := range instances {
		m.instances.Set(id, &instanceData{
			ID: s.ID, ImageID: s.ImageID, InstanceType: s.InstanceType, State: s.State,
			PrivateIP: s.PrivateIP, PublicIP: s.PublicIP, SubnetID: s.SubnetID, VPCID: s.VPCID,
			NetworkID: s.NetworkID, SubnetworkID: s.SubnetworkID, NetworkTags: s.NetworkTags,
			ServiceAccounts: s.Accounts, ServiceAccountScopes: s.AccountScopes,
			SecurityGroups: s.SecurityGroups, Tags: s.Tags, LaunchTime: s.LaunchTime,
			engineBacked: s.EngineBacked, bootScript: s.BootScript, LeasedIP: s.LeasedIP, LeaseHolder: s.LeaseHolder,
		})
		// Re-register with the state machine so lifecycle transitions
		// (Start/Stop/Terminate) validate against the restored state.
		m.sm.SetState(id, s.State)
	}
}

func (m *Mock) restoreStores(snap *gceSnapshot) error {
	loads := []struct {
		src memstore.Frozen
		fn  func(memstore.Frozen) error
	}{
		{snap.SpotRequests, m.spotRequests.Thaw},
		{snap.Templates, m.templates.Thaw},
		{snap.Volumes, m.volumes.Thaw},
		{snap.Snapshots, m.snapshots.Thaw},
		{snap.Images, m.images.Thaw},
		{snap.KeyPairs, m.keyPairs.Thaw},
		{snap.Migs, m.migs.Thaw},
		{snap.InstTemplates, m.instTemplates.Thaw},
		{snap.ProjectConfig, m.projectSettings.Thaw},
	}

	for _, l := range loads {
		if err := l.fn(l.src); err != nil {
			return fmt.Errorf("gce: restore store: %w", err)
		}
	}

	return nil
}

func (m *Mock) restoreASGs(asgs map[string]*asgSnapshot) error {
	for name, a := range asgs {
		ad := &asgData{config: a.Config, policies: memstore.New[driver.ScalingPolicy]()}
		if err := ad.policies.Thaw(a.Policies); err != nil {
			return fmt.Errorf("gce: restore asg policies: %w", err)
		}

		m.asgs.Set(name, ad)
	}

	return nil
}

// ReconcileEngines starts every engine-backed instance again with its startup script.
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
			ImageID: inst.ImageID, UserData: inst.bootScript,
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
