package emr

import (
	"fmt"
	"maps"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// buildNodes gives a new cluster its instance fleets or instance groups.
func (s *Mock) buildNodes(c *driver.Cluster, in *driver.JobFlowInstancesConfig, now time.Time) {
	if len(in.InstanceFleets) == 0 {
		s.buildInstanceGroups(c, in, now)

		return
	}

	c.InstanceCollectionType = collectionFleet

	for i := range in.InstanceFleets {
		c.InstanceFleets = append(c.InstanceFleets, s.buildFleet(c, &in.InstanceFleets[i], now))
	}
}

// buildInstanceGroups populates a driver.Cluster's driver.Instance groups from a RunJobFlow
// Instances Config: explicit InstanceGroups when given, otherwise a MASTER (+
// CORE) pair synthesized from the uniform master/slave driver.Instance types.
func (s *Mock) buildInstanceGroups(c *driver.Cluster, in *driver.JobFlowInstancesConfig, now time.Time) {
	if len(in.InstanceGroups) > 0 {
		for i := range in.InstanceGroups {
			c.InstanceGroups = append(c.InstanceGroups, s.buildGroup(c, &in.InstanceGroups[i], now))
		}

		return
	}

	if in.MasterInstanceType == nil {
		return
	}

	master := driver.InstanceGroupConfigInput{
		Name: strPtr("Master"), InstanceRole: roleMaster,
		InstanceType: in.MasterInstanceType, InstanceCount: int32Ptr(1),
	}
	c.InstanceGroups = append(c.InstanceGroups, s.buildGroup(c, &master, now))

	coreCount := derefInt32(in.InstanceCount) - 1
	if coreCount <= 0 {
		return
	}

	slaveType := in.SlaveInstanceType
	if slaveType == nil {
		slaveType = in.MasterInstanceType
	}

	core := driver.InstanceGroupConfigInput{
		Name: strPtr("Core"), InstanceRole: roleCore,
		InstanceType: slaveType, InstanceCount: int32Ptr(coreCount),
	}
	c.InstanceGroups = append(c.InstanceGroups, s.buildGroup(c, &core, now))
}

// buildGroup creates one instance group (and its instances) and indexes it for
// ModifyInstanceGroups lookup.
func (s *Mock) buildGroup(c *driver.Cluster, cfg *driver.InstanceGroupConfigInput, now time.Time) *driver.InstanceGroup {
	g := &driver.InstanceGroup{
		ID:               s.newID("ig-"),
		Name:             deref(cfg.Name),
		GroupType:        groupTypeOrDefault(cfg.InstanceRole),
		InstanceType:     deref(cfg.InstanceType),
		Market:           marketOrDefault(cfg.Market),
		BidPrice:         deref(cfg.BidPrice),
		Requested:        derefInt32(cfg.InstanceCount),
		State:            nodeStateOf(c.State),
		Created:          now,
		CustomAmiID:      deref(cfg.CustomAmiID),
		Configurations:   cloneSlice(cfg.Configurations),
		EbsConfiguration: clonePtr(cfg.EbsConfiguration),
	}

	if g.State == nodeRunning {
		g.Ready = &now
	}

	if cfg.AutoScalingPolicy != nil {
		g.AutoScaling = storedAutoScaling(c.ID, cfg.AutoScalingPolicy)
	}

	s.fillInstances(c, g, now)
	s.groups.Set(g.ID, copyGroup(g))

	return g
}

// fillInstances grows or shrinks a group's instance list to match its requested
// count, assigning deterministic ids and private addresses.
func (s *Mock) fillInstances(c *driver.Cluster, g *driver.InstanceGroup, now time.Time) {
	want := int(min(g.Requested, maxInstancesPerGroup))

	for len(g.Instances) > want {
		last := len(g.Instances) - 1
		c.RetiredInstanceHours += nodeHours(c, g.Instances[last], now)
		g.Instances = g.Instances[:last]
	}

	others := len(allInstances(c))
	if findGroup(c, g.ID) != nil {
		others -= len(g.Instances)
	}

	for len(g.Instances) < want {
		inst := s.newInstance(c, others+len(g.Instances), now)
		inst.GroupID = g.ID
		inst.InstanceType = g.InstanceType
		inst.Market = g.Market
		g.Instances = append(g.Instances, inst)
	}

	g.Running = runningNodes(g.Instances)
}

// newInstance builds one node in its cluster's current state. index is how many
// nodes the cluster already has; it picks the private address.
func (s *Mock) newInstance(c *driver.Cluster, index int, now time.Time) *driver.Instance {
	const hosts = 254

	host := (index+1)%hosts + 1
	inst := &driver.Instance{
		ID:         s.newID("ci-"),
		PrivateIP:  fmt.Sprintf("10.0.0.%d", host),
		PrivateDNS: fmt.Sprintf("ip-10-0-0-%d.ec2.internal", host),
		State:      nodeStateOf(c.State),
		Created:    now,
	}
	inst.Ec2InstanceID = fmt.Sprintf("i-%013X", s.nextID)

	if inst.State == nodeRunning {
		inst.Ready = &now
	}

	return inst
}

// masterPublicDNS returns the DNS name EMR reports for a driver.Cluster's master node,
// taken from the first driver.Instance of the MASTER group. Clusters on a private
// subnet report the private DNS name; the emulator always runs on private
// addressing, so it echoes the master driver.Instance's private DNS (empty when the
// driver.Cluster has no master driver.Instance).
func masterPublicDNS(c *driver.Cluster) string {
	for _, g := range c.InstanceGroups {
		if g.GroupType != roleMaster || len(g.Instances) == 0 {
			continue
		}

		return g.Instances[0].PrivateDNS
	}

	for _, f := range c.InstanceFleets {
		if f.FleetType == roleMaster && len(f.Instances) > 0 {
			return f.Instances[0].PrivateDNS
		}
	}

	return ""
}

// recordBootstrap stores a driver.Cluster's bootstrap actions from a RunJobFlow request.
func recordBootstrap(c *driver.Cluster, actions []driver.BootstrapActionConfigInput) {
	for _, a := range actions {
		ba := driver.BootstrapAction{Name: deref(a.Name)}
		if a.ScriptBootstrapAction != nil {
			ba.ScriptPath = deref(a.ScriptBootstrapAction.Path)
			ba.Args = slices.Clone(a.ScriptBootstrapAction.Args)
		}

		c.BootstrapActions = append(c.BootstrapActions, ba)
	}
}

// AddInstanceGroups appends driver.Instance groups to a live driver.Cluster (AddInstanceGroups).
func (s *Mock) AddInstanceGroups(
	clusterID string, groups []driver.InstanceGroupConfigInput,
) (result *driver.Cluster, groupIDs []string, err error) {
	now, done := s.begin()
	defer done()

	c, err := s.liveCluster(clusterID)
	if err != nil {
		return nil, nil, err
	}

	if err := requireCollection(c, collectionGroup); err != nil {
		return nil, nil, err
	}

	if err := validateGroupCounts(groups, 0); err != nil {
		return nil, nil, err
	}

	if err := validateGroupPolicies(groups); err != nil {
		return nil, nil, err
	}

	ids := make([]string, 0, len(groups))

	for i := range groups {
		g := s.buildGroup(c, &groups[i], now)
		c.InstanceGroups = append(c.InstanceGroups, g)
		ids = append(ids, g.ID)
	}

	s.saveCluster(c)

	return viewCluster(c, now), ids, nil
}

// ModifyInstanceGroups resizes and reconfigures instance groups by id
// (ModifyInstanceGroups).
func (s *Mock) ModifyInstanceGroups(configs []driver.InstanceGroupModifyInput) error {
	now, done := s.begin()
	defer done()

	if err := s.validateModifyInstanceGroups(configs); err != nil {
		return err
	}

	for i := range configs {
		cfg := &configs[i]

		c := s.clusterOf(deref(cfg.InstanceGroupID))
		if c == nil {
			continue
		}

		g := findGroup(c, deref(cfg.InstanceGroupID))
		reconfigureGroup(g, cfg)

		if cfg.InstanceCount != nil {
			g.Requested = *cfg.InstanceCount
			s.fillInstances(c, g, now)
		}

		s.saveCluster(c)
	}

	return nil
}

const (
	reconfigureOverwrite = "OVERWRITE"
	reconfigureMerge     = "MERGE"
)

// reconfigureGroup applies the Configurations of a ModifyInstanceGroups entry.
// OVERWRITE, the default, replaces the group's configurations; MERGE updates
// the properties of the classifications named and keeps the rest.
func reconfigureGroup(g *driver.InstanceGroup, cfg *driver.InstanceGroupModifyInput) {
	if len(cfg.Configurations) == 0 {
		return
	}

	next := cloneSlice(cfg.Configurations)
	if cfg.ReconfigurationType == reconfigureMerge {
		next = mergeConfigurations(cloneSlice(g.Configurations), next)
	}

	g.Configurations = next
	g.ConfigurationsVersion++
}

func mergeConfigurations(current, changes []driver.Configuration) []driver.Configuration {
	for i := range changes {
		change := &changes[i]

		at := slices.IndexFunc(current, func(c driver.Configuration) bool {
			return deref(c.Classification) == deref(change.Classification)
		})
		if at < 0 {
			current = append(current, *change)

			continue
		}

		if current[at].Properties == nil {
			current[at].Properties = change.Properties
		} else {
			maps.Copy(current[at].Properties, change.Properties)
		}

		current[at].Configurations = mergeConfigurations(current[at].Configurations, change.Configurations)
	}

	return current
}

func (s *Mock) validateModifyInstanceGroups(configs []driver.InstanceGroupModifyInput) error {
	for _, cfg := range configs {
		g, ok := s.groups.Get(deref(cfg.InstanceGroupID))
		if !ok {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Instance group id '%s' is not valid.", deref(cfg.InstanceGroupID))
		}

		c := s.clusterOf(g.ID)
		if c != nil && isTerminal(c.State) {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"Instance group '%s' cannot be modified because the cluster is terminated.", g.ID)
		}

		if err := validateEnum("reconfigurationType", cfg.ReconfigurationType,
			reconfigureOverwrite, reconfigureMerge); err != nil {
			return err
		}

		if cfg.InstanceCount == nil {
			continue
		}

		if *cfg.InstanceCount < 0 {
			return validationErrorf("InstanceCount for instance group '%s' can't be negative.", g.ID)
		}

		if *cfg.InstanceCount > maxInstancesPerGroup {
			return validationErrorf("InstanceCount for instance group '%s' must not exceed %d, got %d.",
				g.ID, maxInstancesPerGroup, *cfg.InstanceCount)
		}
	}

	return nil
}

// clusterOf returns the driver.Cluster that owns driver.Instance group groupID, or nil.
func (s *Mock) clusterOf(groupID string) *driver.Cluster {
	for _, c := range s.clusters.All() {
		if findGroup(c, groupID) != nil {
			return copyCluster(c)
		}
	}

	return nil
}

// ListInstanceGroups returns a driver.Cluster's driver.Instance groups (ListInstanceGroups).
func (s *Mock) ListInstanceGroups(clusterID string) ([]*driver.InstanceGroup, error) {
	_, done := s.begin()
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	if err := requireCollection(c, collectionGroup); err != nil {
		return nil, err
	}

	out := make([]*driver.InstanceGroup, 0, len(c.InstanceGroups))
	for _, g := range c.InstanceGroups {
		out = append(out, copyGroup(g))
	}

	return out, nil
}

// ListInstances returns a driver.Cluster's instances, filtered by group id/type and
// state (ListInstances).
func (s *Mock) ListInstances(clusterID string, f driver.InstanceFilter) ([]*driver.Instance, error) {
	_, done := s.begin()
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	if f.HasFleet() && f.HasGroup() {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"Instance group and instance fleet filters cannot be used together.")
	}

	var out []*driver.Instance

	for _, inst := range selectedInstances(c, f) {
		if matchesInstance(f, inst) {
			out = append(out, copyInstance(inst))
		}
	}

	return out, nil
}

// selectedInstances returns the instances of the groups and fleets f selects.
func selectedInstances(c *driver.Cluster, f driver.InstanceFilter) []*driver.Instance {
	var out []*driver.Instance

	for _, g := range c.InstanceGroups {
		if matchesGroup(f, g) {
			out = append(out, g.Instances...)
		}
	}

	for _, fl := range c.InstanceFleets {
		if matchesFleet(f, fl) {
			out = append(out, fl.Instances...)
		}
	}

	return out
}

// ListBootstrapActions returns a driver.Cluster's bootstrap actions (ListBootstrapActions).
func (s *Mock) ListBootstrapActions(clusterID string) ([]driver.BootstrapAction, error) {
	_, done := s.begin()
	defer done()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	out := make([]driver.BootstrapAction, 0, len(c.BootstrapActions))
	for _, ba := range c.BootstrapActions {
		out = append(out, copyBootstrap(ba))
	}

	return out, nil
}

// groupTypeOrDefault returns the driver.Instance role, defaulting empty to TASK.
func groupTypeOrDefault(role string) string {
	if role == "" {
		return roleTask
	}

	return role
}

// marketOrDefault returns the market, defaulting empty to ON_DEMAND.
func marketOrDefault(market string) string {
	if market == "" {
		return marketOnDemand
	}

	return market
}

func strPtr(s string) *string { return &s }

func int32Ptr(v int32) *int32 { return &v }

func findGroup(c *driver.Cluster, id string) *driver.InstanceGroup {
	for _, g := range c.InstanceGroups {
		if g.ID == id {
			return g
		}
	}

	return nil
}

// requireCollection rejects an instance-group operation on an instance-fleet
// cluster and the reverse.
func requireCollection(c *driver.Cluster, want string) error {
	got := collectionGroup
	if c.InstanceCollectionType == collectionFleet {
		got = collectionFleet
	}

	if got == want {
		return nil
	}

	if want == collectionFleet {
		return cerrors.New(cerrors.InvalidArgument,
			"Instance fleets and instance groups are mutually exclusive. The EMR cluster specified in the request uses instance groups. "+
				"The operation requires a cluster that uses instance fleets.")
	}

	return cerrors.New(cerrors.InvalidArgument,
		"Instance fleets and instance groups are mutually exclusive. The EMR cluster specified in the request uses instance fleets. "+
			"The operation requires a cluster that uses instance groups.")
}
