package compute

import (
	"context"
	"encoding/json"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Instance pool lifecycle states.
const (
	poolRunning = "RUNNING"
	poolStopped = "STOPPED"
)

// percent is the divisor a PercentChangeInCapacity adjustment scales by.
const percent = 100

// maxPoolSize bounds a pool, so an oversized size cannot drive an unbounded
// number of launches.
const maxPoolSize = 1000

type poolData struct {
	ID              string
	Name            string
	Size            int
	MinSize         int
	MaxSize         int
	State           string
	CreatedAt       string
	Tags            map[string]string
	ConfigurationID string
	Placements      []driver.OCIPoolPlacement
	LoadBalancers   []driver.OCIPoolLoadBalancer
	InstanceIDs     []string
	HealthCheckType string
	HealthGrace     int
	Launch          driver.InstanceConfig
	// policies locks itself, so clones of the pool share it.
	policies *memstore.Store[driver.ScalingPolicy] //clonegen:share
}

// poolFields is poolData's field set without its JSON methods, so the two
// below can marshal the plain fields without recursing.
type poolFields poolData

// poolJSON is poolData's snapshot form. The scaling policies live in a nested
// store JSON cannot see, so they round-trip as a map beside the plain fields.
type poolJSON struct {
	poolFields
	Policies map[string]driver.ScalingPolicy `json:"policies,omitempty"`
}

// MarshalJSON dumps the pool with its scaling policies.
func (p *poolData) MarshalJSON() ([]byte, error) {
	out := poolJSON{poolFields: poolFields(*p)}
	if p.policies != nil {
		out.Policies = p.policies.All()
	}

	return json.Marshal(out)
}

// UnmarshalJSON rebuilds the pool and its policy store, which is never nil on
// a live pool and must not be after a restore either.
func (p *poolData) UnmarshalJSON(data []byte) error {
	var in poolJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}

	*p = poolData(in.poolFields)
	p.policies = memstore.New[driver.ScalingPolicy]()

	for name, policy := range in.Policies {
		p.policies.Set(name, policy)
	}

	return nil
}

// CreateAutoScalingGroup creates an instance pool and launches its instances.
//
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) CreateAutoScalingGroup(
	ctx context.Context, cfg driver.AutoScalingGroupConfig,
) (*driver.AutoScalingGroup, error) {
	if err := m.reservePool(ctx, cfg); err != nil {
		return nil, err
	}

	// The instances are launched with m.mu released: a launch reaches into
	// the VCN service for a VNIC, and Compute's lock must not span that.
	if err := m.syncPool(ctx, cfg.Name); err != nil {
		return nil, err
	}

	return m.GetAutoScalingGroup(ctx, cfg.Name)
}

// reservePool stores an empty instance pool, validating the request first.
//
//nolint:gocritic // hugeParam: mirrors CreateAutoScalingGroup.
func (m *Mock) reservePool(ctx context.Context, cfg driver.AutoScalingGroupConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance pool name is required")
	}

	if m.poolByName(cfg.Name) != nil {
		return cerrors.Newf(cerrors.AlreadyExists, "instance pool %q already exists", cfg.Name)
	}

	if err := validateSize(cfg.DesiredCapacity, cfg.MinSize, cfg.MaxSize); err != nil {
		return err
	}

	id := m.newOCID(typeInstancePool)
	p := &poolData{
		ID:              id,
		Name:            cfg.Name,
		Size:            cfg.DesiredCapacity,
		MinSize:         cfg.MinSize,
		MaxSize:         cfg.MaxSize,
		State:           poolRunning,
		CreatedAt:       m.now(),
		Tags:            copyTags(cfg.Tags),
		HealthCheckType: cfg.HealthCheckType,
		HealthGrace:     cfg.HealthCheckGrace,
		Launch:          cfg.InstanceConfig.Clone(),
		InstanceIDs:     []string{},
		policies:        memstore.New[driver.ScalingPolicy](),
	}

	if len(cfg.AvailabilityZones) > 0 {
		p.Placements = make([]driver.OCIPoolPlacement, 0, len(cfg.AvailabilityZones))
		for _, ad := range cfg.AvailabilityZones {
			p.Placements = append(p.Placements, driver.OCIPoolPlacement{
				AvailabilityDomain: ad,
				PrimarySubnetID:    cfg.InstanceConfig.SubnetID,
			})
		}
	}

	m.pools.Set(id, p)
	m.record(id, m.callCompartment(ctx))

	return nil
}

// validateSize rejects a desired capacity outside its bounds.
func validateSize(desired, minSize, maxSize int) error {
	if desired < 0 || minSize < 0 || maxSize < 0 {
		return cerrors.New(cerrors.InvalidArgument, "instance pool sizes cannot be negative")
	}

	if maxSize > 0 && minSize > maxSize {
		return cerrors.Newf(cerrors.InvalidArgument, "min size %d exceeds max size %d", minSize, maxSize)
	}

	if desired > maxPoolSize {
		return cerrors.Newf(cerrors.InvalidArgument,
			"instance pool size %d exceeds the maximum of %d", desired, maxPoolSize)
	}

	if maxSize > 0 && desired > maxSize {
		return cerrors.Newf(cerrors.InvalidArgument, "desired capacity %d exceeds max size %d", desired, maxSize)
	}

	if desired < minSize {
		return cerrors.Newf(cerrors.InvalidArgument, "desired capacity %d is below min size %d", desired, minSize)
	}

	return nil
}

// poolDelta is what a pool still has to do to reach its size.
type poolDelta struct {
	PoolID string
	Launch driver.InstanceConfig
	Want   int
	Have   int
	// Newest is the instance a shrink terminates next.
	Newest string
	// Compartment is the pool's, which its instances are launched in.
	Compartment string
}

// syncPool brings a pool's membership to its size, one instance at a time. It
// must be called without m.mu held: launching and terminating both take it.
func (m *Mock) syncPool(ctx context.Context, name string) error {
	for {
		delta, ok := m.poolDelta(name)
		if !ok {
			return poolNotFound(name)
		}

		switch {
		case delta.Have < delta.Want:
			instances, err := m.RunInstances(scope.WithCompartment(ctx, delta.Compartment), delta.Launch, 1)
			if err != nil {
				return err
			}

			m.addPoolMember(delta.PoolID, instances[0].ID)
		case delta.Have > delta.Want:
			// m.mu is released across the terminate, so a concurrent resize may
			// have taken this instance already. It being gone is the shrink
			// this iteration wanted, not an error.
			err := m.TerminateInstance(ctx, delta.Newest, false)
			if err != nil && cerrors.GetCode(err) != cerrors.NotFound {
				return err
			}

			m.removePoolMember(delta.PoolID, delta.Newest)
		default:
			return nil
		}
	}
}

// poolDelta reports what a pool still has to do to reach its size.
func (m *Mock) poolDelta(name string) (poolDelta, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.poolByName(name)
	if p == nil {
		return poolDelta{}, false
	}

	delta := poolDelta{
		PoolID: p.ID, Launch: p.Launch.Clone(), Want: p.Size, Have: len(p.InstanceIDs), Compartment: m.compartmentLocked(p.ID),
	}
	if len(p.InstanceIDs) > 0 {
		delta.Newest = p.InstanceIDs[len(p.InstanceIDs)-1]
	}

	return delta, true
}

func (m *Mock) addPoolMember(poolID, instanceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pools.Update(poolID, func(p *poolData) *poolData {
		p.InstanceIDs = append(p.InstanceIDs, instanceID)

		return p
	})

	m.details.Update(instanceID, func(d driver.OCIInstanceDetails) driver.OCIInstanceDetails {
		d.InstancePoolID = poolID

		return d
	})
}

func (m *Mock) removePoolMember(poolID, instanceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pools.Update(poolID, func(p *poolData) *poolData {
		p.InstanceIDs = slices.DeleteFunc(p.InstanceIDs, func(id string) bool { return id == instanceID })

		return p
	})
}

// DeleteAutoScalingGroup terminates an instance pool and its instances. Real
// OCI refuses a non-empty pool unless the caller forces it.
func (m *Mock) DeleteAutoScalingGroup(ctx context.Context, name string, forceDelete bool) error {
	id, members, err := m.poolMembers(name)
	if err != nil {
		return err
	}

	if len(members) > 0 && !forceDelete {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"instance pool %q still has %d instances", name, len(members))
	}

	for _, instanceID := range members {
		if err := m.TerminateInstance(ctx, instanceID, false); err != nil {
			return err
		}
	}

	return m.dropPool(id)
}

// TerminateInstancePool terminates a pool by OCID, which is how OCI addresses
// it. Its instances go with it.
//
//cloudemu:operation workrequest
func (m *Mock) TerminateInstancePool(ctx context.Context, id string) error {
	name, err := m.poolName(id)
	if err != nil {
		return err
	}

	return m.DeleteAutoScalingGroup(ctx, name, true)
}

func (m *Mock) poolMembers(name string) (id string, members []string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.poolByName(name)
	if p == nil {
		return "", nil, poolNotFound(name)
	}

	return p.ID, copyStrings(p.InstanceIDs), nil
}

func (m *Mock) poolName(id string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, ok := m.pools.Get(id)
	if !ok {
		return "", poolNotFound(id)
	}

	return p.Name, nil
}

func (m *Mock) dropPool(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.pools.Has(id) {
		return poolNotFound(id)
	}

	m.pools.Delete(id)
	m.forget(id)

	return nil
}

// GetAutoScalingGroup returns an instance pool by display name.
func (m *Mock) GetAutoScalingGroup(_ context.Context, name string) (*driver.AutoScalingGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.poolByName(name)
	if p == nil {
		return nil, poolNotFound(name)
	}

	out := toASG(p)

	return &out, nil
}

// ListAutoScalingGroups returns every instance pool.
func (m *Mock) ListAutoScalingGroups(_ context.Context) ([]driver.AutoScalingGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return describeResources(m.pools, nil, toASG), nil
}

// UpdateAutoScalingGroup resizes an instance pool.
func (m *Mock) UpdateAutoScalingGroup(ctx context.Context, name string, desired, minSize, maxSize int) error {
	if err := m.resizePool(name, desired, minSize, maxSize); err != nil {
		return err
	}

	return m.syncPool(ctx, name)
}

// SetDesiredCapacity resizes an instance pool to a new instance count.
func (m *Mock) SetDesiredCapacity(ctx context.Context, name string, desired int) error {
	if err := m.resizePool(name, desired, -1, -1); err != nil {
		return err
	}

	return m.syncPool(ctx, name)
}

// resizePool records a pool's new bounds. A negative bound leaves it alone.
func (m *Mock) resizePool(name string, desired, minSize, maxSize int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.poolByName(name)
	if p == nil {
		return poolNotFound(name)
	}

	wantMin, wantMax := p.MinSize, p.MaxSize
	if minSize >= 0 {
		wantMin = minSize
	}

	if maxSize >= 0 {
		wantMax = maxSize
	}

	if err := validateSize(desired, wantMin, wantMax); err != nil {
		return err
	}

	m.pools.Update(p.ID, func(p *poolData) *poolData {
		p.Size, p.MinSize, p.MaxSize = desired, wantMin, wantMax

		return p
	})

	return nil
}

// PutScalingPolicy records a scaling policy on an instance pool. Real OCI
// keeps these in the separate Autoscaling API (/20181001), which this handler
// does not serve; the policy is stored so the portable API round-trips it.
//
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) PutScalingPolicy(_ context.Context, policy driver.ScalingPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.poolByName(policy.AutoScalingGroup)
	if p == nil {
		return poolNotFound(policy.AutoScalingGroup)
	}

	if policy.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "scaling policy name is required")
	}

	p.policies.Set(policy.Name, policy)

	return nil
}

// DeleteScalingPolicy removes a scaling policy from an instance pool.
func (m *Mock) DeleteScalingPolicy(_ context.Context, asgName, policyName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.poolByName(asgName)
	if p == nil {
		return poolNotFound(asgName)
	}

	if !p.policies.Delete(policyName) {
		return cerrors.Newf(cerrors.NotFound, "scaling policy %q not found", policyName)
	}

	return nil
}

// ExecuteScalingPolicy applies a scaling policy's adjustment to its pool.
func (m *Mock) ExecuteScalingPolicy(ctx context.Context, asgName, policyName string) error {
	desired, err := m.policyTarget(asgName, policyName)
	if err != nil {
		return err
	}

	return m.SetDesiredCapacity(ctx, asgName, desired)
}

// policyTarget resolves the size a policy's adjustment asks for.
func (m *Mock) policyTarget(asgName, policyName string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.poolByName(asgName)
	if p == nil {
		return 0, poolNotFound(asgName)
	}

	policy, ok := p.policies.Get(policyName)
	if !ok {
		return 0, cerrors.Newf(cerrors.NotFound, "scaling policy %q not found", policyName)
	}

	var desired int

	switch policy.AdjustmentType {
	case "ExactCapacity":
		desired = policy.ScalingAdjustment
	case "PercentChangeInCapacity":
		desired = p.Size + p.Size*policy.ScalingAdjustment/percent
	default:
		desired = p.Size + policy.ScalingAdjustment
	}

	if desired < p.MinSize {
		desired = p.MinSize
	}

	if p.MaxSize > 0 && desired > p.MaxSize {
		desired = p.MaxSize
	}

	return desired, nil
}

// CreateInstancePool creates a pool from an instance configuration, which is
// how OCI creates one.
//
//cloudemu:operation workrequest
func (m *Mock) CreateInstancePool(
	ctx context.Context, displayName, configurationID string, size int,
	placements []driver.OCIPoolPlacement, tags map[string]string,
) (*driver.OCIInstancePool, error) {
	if err := ocierr.CheckCompartment(ctx); err != nil {
		return nil, err
	}

	if err := ocierr.Required("instanceConfigurationId", configurationID); err != nil {
		return nil, err
	}

	launch, _, err := m.launchConfigOf(configurationID, poolOverrides(placements))
	if err != nil {
		return nil, err
	}

	name := orDefault(displayName, configurationID)

	cfg := driver.AutoScalingGroupConfig{
		Name:            name,
		MinSize:         0,
		MaxSize:         maxPoolSize,
		DesiredCapacity: size,
		InstanceConfig:  launch,
		Tags:            tags,
	}

	for _, p := range placements {
		cfg.AvailabilityZones = append(cfg.AvailabilityZones, p.AvailabilityDomain)
	}

	if err := m.reservePool(ctx, cfg); err != nil {
		return nil, err
	}

	if err := m.bindPoolConfiguration(name, configurationID, placements); err != nil {
		return nil, err
	}

	if err := m.syncPool(ctx, name); err != nil {
		return nil, err
	}

	return m.instancePoolByName(name)
}

// poolOverrides turns a pool's placement into the launch overrides its
// instances take.
func poolOverrides(placements []driver.OCIPoolPlacement) *driver.OCILaunchSpec {
	if len(placements) == 0 {
		return nil
	}

	return &driver.OCILaunchSpec{
		AvailabilityDomain: placements[0].AvailabilityDomain,
		SubnetID:           placements[0].PrimarySubnetID,
	}
}

func (m *Mock) bindPoolConfiguration(name, configurationID string, placements []driver.OCIPoolPlacement) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	p := m.poolByName(name)
	if p == nil {
		return poolNotFound(name)
	}

	m.pools.Update(p.ID, func(p *poolData) *poolData {
		p.ConfigurationID = configurationID
		p.Placements = slices.Clone(placements)

		for i := range placements {
			p.Placements[i] = placements[i].Clone()
		}

		return p
	})

	return nil
}

// GetInstancePool returns one instance pool by OCID.
func (m *Mock) GetInstancePool(_ context.Context, id string) (*driver.OCIInstancePool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, ok := m.pools.Get(id)
	if !ok {
		return nil, poolNotFound(id)
	}

	out := toInstancePool(p)

	return &out, nil
}

func (m *Mock) instancePoolByName(name string) (*driver.OCIInstancePool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p := m.poolByName(name)
	if p == nil {
		return nil, poolNotFound(name)
	}

	out := toInstancePool(p)

	return &out, nil
}

// ListInstancePools returns the instance pools in a compartment.
func (m *Mock) ListInstancePools(_ context.Context, compartmentID string) ([]driver.OCIInstancePool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.OCIInstancePool, 0)

	for _, p := range m.pools.SortedValues() {
		if s, _ := m.scopes.Get(p.ID); s.Compartment != compartmentID {
			continue
		}

		out = append(out, toInstancePool(p))
	}

	return out, nil
}

// UpdateInstancePool changes a pool's display name, size and tags by OCID.
//
//cloudemu:operation workrequest
func (m *Mock) UpdateInstancePool(ctx context.Context, id string, upd driver.OCIUpdate, size int) (*driver.OCIInstancePool, error) {
	name, err := m.poolName(id)
	if err != nil {
		return nil, err
	}

	if size >= 0 {
		if err := m.resizePool(name, size, -1, -1); err != nil {
			return nil, err
		}

		if err := m.syncPool(ctx, name); err != nil {
			return nil, err
		}
	}

	if err := m.renamePool(id, upd); err != nil {
		return nil, err
	}

	return m.GetInstancePool(ctx, id)
}

func (m *Mock) renamePool(id string, upd driver.OCIUpdate) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.pools.Has(id) {
		return poolNotFound(id)
	}

	m.pools.Update(id, func(p *poolData) *poolData {
		if upd.DisplayName != nil {
			p.Name = *upd.DisplayName
		}

		if upd.Tags != nil {
			p.Tags = replaceTags(p.Tags, upd.Tags)
		}

		return p
	})

	return nil
}

// membersInState narrows a pool's instances to those in the given state.
func (m *Mock) membersInState(ids []string, state string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]string, 0, len(ids))

	for _, id := range ids {
		if inst, ok := m.instances.Get(id); ok && inst.State == state {
			out = append(out, id)
		}
	}

	return out
}

// InstancePoolAction starts, stops or resets every instance in a pool.
//
//cloudemu:operation workrequest
func (m *Mock) InstancePoolAction(ctx context.Context, id, action string) (*driver.OCIInstancePool, error) {
	members, err := m.poolMemberIDs(id)
	if err != nil {
		return nil, err
	}

	var state string

	switch action {
	case driver.OCIPoolActionStart:
		err, state = m.StartInstances(ctx, members), poolRunning
	case driver.OCIPoolActionStop, driver.OCIPoolActionSoftStop:
		// A pool action applies to the pool, so members already stopped are
		// skipped rather than failing the whole pool on STOP's IncorrectState.
		err, state = m.StopInstances(ctx, m.membersInState(members, driver.StateRunning)), poolStopped
	case driver.OCIPoolActionReset, driver.OCIPoolActionSoftReset:
		err, state = m.RebootInstances(ctx, members), poolRunning
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"unsupported instance pool action %q: use START, STOP, SOFTSTOP, RESET or SOFTRESET", action)
	}

	if err != nil {
		return nil, err
	}

	m.setPoolState(id, state)

	return m.GetInstancePool(ctx, id)
}

func (m *Mock) poolMemberIDs(id string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, ok := m.pools.Get(id)
	if !ok {
		return nil, poolNotFound(id)
	}

	return copyStrings(p.InstanceIDs), nil
}

func (m *Mock) setPoolState(id, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.pools.Update(id, func(p *poolData) *poolData {
		p.State = state

		return p
	})
}

// ListInstancePoolInstances returns a pool's member instances.
func (m *Mock) ListInstancePoolInstances(_ context.Context, id string) ([]driver.OCIPoolInstance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	p, ok := m.pools.Get(id)
	if !ok {
		return nil, poolNotFound(id)
	}

	out := make([]driver.OCIPoolInstance, 0, len(p.InstanceIDs))

	for _, instanceID := range p.InstanceIDs {
		inst, held := m.instances.Get(instanceID)
		if !held {
			continue
		}

		d, _ := m.details.Get(instanceID)
		out = append(out, driver.OCIPoolInstance{
			ID:                 instanceID,
			InstanceID:         instanceID,
			AvailabilityDomain: inst.AD,
			DisplayName:        d.DisplayName,
			Shape:              inst.Shape,
			State:              inst.State,
			TimeCreated:        inst.LaunchTime,
		})
	}

	return out, nil
}

// poolByName finds an instance pool by display name. The caller holds m.mu.
func (m *Mock) poolByName(name string) *poolData {
	for _, p := range m.pools.SortedValues() {
		if p.Name == name {
			return p
		}
	}

	return nil
}

func toASG(p *poolData) driver.AutoScalingGroup {
	zones := make([]string, 0, len(p.Placements))
	for _, pl := range p.Placements {
		zones = append(zones, pl.AvailabilityDomain)
	}

	status := "Active"
	if p.State == poolStopped {
		status = "Stopped"
	}

	return driver.AutoScalingGroup{
		Name:              p.Name,
		MinSize:           p.MinSize,
		MaxSize:           p.MaxSize,
		DesiredCapacity:   p.Size,
		CurrentSize:       len(p.InstanceIDs),
		InstanceIDs:       copyStrings(p.InstanceIDs),
		Status:            status,
		HealthCheckType:   p.HealthCheckType,
		CreatedAt:         p.CreatedAt,
		Tags:              copyTags(p.Tags),
		AvailabilityZones: zones,
	}
}

func toInstancePool(p *poolData) driver.OCIInstancePool {
	p = p.Clone()

	return driver.OCIInstancePool{
		ID:                      p.ID,
		DisplayName:             p.Name,
		InstanceConfigurationID: p.ConfigurationID,
		Size:                    p.Size,
		LifecycleState:          p.State,
		Placements:              p.Placements,
		LoadBalancers:           p.LoadBalancers,
		InstanceIDs:             p.InstanceIDs,
		TimeCreated:             p.CreatedAt,
		Tags:                    copyTags(p.Tags),
	}
}

func poolNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "instance pool %q not found", id)
}
