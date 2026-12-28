package emr

import (
	"context"
	"fmt"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// buildInstanceGroups populates a driver.Cluster's driver.Instance groups from a RunJobFlow
// Instances Config: explicit InstanceGroups when given, otherwise a MASTER (+
// CORE) pair synthesized from the uniform master/slave driver.Instance types.
func (s *Mock) buildInstanceGroups(c *driver.Cluster, in *driver.JobFlowInstancesConfig, now time.Time) {
	if in == nil {
		return
	}

	if len(in.InstanceGroups) > 0 {
		for _, cfg := range in.InstanceGroups {
			c.InstanceGroups = append(c.InstanceGroups, s.buildGroup(c, &cfg, now))
		}

		return
	}

	if in.MasterInstanceType == nil {
		return
	}

	master := driver.InstanceGroupConfigInput{
		Name: strPtr("Master"), InstanceRole: "MASTER",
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
		Name: strPtr("Core"), InstanceRole: "CORE",
		InstanceType: slaveType, InstanceCount: int32Ptr(coreCount),
	}
	c.InstanceGroups = append(c.InstanceGroups, s.buildGroup(c, &core, now))
}

// buildGroup creates one running driver.Instance group (and its instances) and indexes
// it for ModifyInstanceGroups lookup.
func (s *Mock) buildGroup(c *driver.Cluster, cfg *driver.InstanceGroupConfigInput, now time.Time) *driver.InstanceGroup {
	count := derefInt32(cfg.InstanceCount)
	g := &driver.InstanceGroup{
		ID:           s.newID("ig-"),
		Name:         deref(cfg.Name),
		GroupType:    groupTypeOrDefault(cfg.InstanceRole),
		InstanceType: deref(cfg.InstanceType),
		Market:       marketOrDefault(cfg.Market),
		BidPrice:     deref(cfg.BidPrice),
		Requested:    count,
		Running:      count,
		State:        igStateRunning,
		Created:      now,

		Configurations: copyConfigurations(cfg.Configurations),
	}

	s.fillInstances(c, g, now)
	s.groups.Set(g.ID, copyGroup(g))

	return g
}

// fillInstances grows or shrinks a group's driver.Instance list to match its running
// count, assigning deterministic ids and private addresses.
func (s *Mock) fillInstances(c *driver.Cluster, g *driver.InstanceGroup, now time.Time) {
	want := int(g.Running)
	if want > maxInstancesPerGroup {
		want = maxInstancesPerGroup
	}

	for len(g.Instances) > want {
		g.Instances = g.Instances[:len(g.Instances)-1]
	}

	for len(g.Instances) < want {
		octet := countInstances(c) + 1
		g.Instances = append(g.Instances, &driver.Instance{
			ID:            s.newID("ci-"),
			Ec2InstanceID: fmt.Sprintf("i-%013X", s.nextID),
			GroupID:       g.ID,
			InstanceType:  g.InstanceType,
			Market:        g.Market,
			PrivateIP:     fmt.Sprintf("10.0.0.%d", octet%254+1),
			PrivateDNS:    fmt.Sprintf("ip-10-0-0-%d.ec2.internal", octet%254+1),
			State:         instanceStateRunning,
			Created:       now,
		})
	}
}

// masterPublicDNS returns the DNS name EMR reports for a driver.Cluster's master node,
// taken from the first driver.Instance of the MASTER group. Clusters on a private
// subnet report the private DNS name; the emulator always runs on private
// addressing, so it echoes the master driver.Instance's private DNS (empty when the
// driver.Cluster has no master driver.Instance).
func masterPublicDNS(c *driver.Cluster) string {
	for _, g := range c.InstanceGroups {
		if g.GroupType != "MASTER" || len(g.Instances) == 0 {
			continue
		}

		return g.Instances[0].PrivateDNS
	}

	return ""
}

// countInstances returns the total driver.Instance count across a driver.Cluster's groups.
func countInstances(c *driver.Cluster) int {
	total := 0
	for _, g := range c.InstanceGroups {
		total += len(g.Instances)
	}

	return total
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
	_ context.Context, clusterID string, groups []driver.InstanceGroupConfigInput,
) (result *driver.Cluster, groupIDs []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, ok := s.clusterCopy(clusterID)
	if !ok {
		return nil, nil, notFound(clusterID)
	}

	if isTerminal(c.State) {
		return nil, nil, cerrors.Newf(cerrors.FailedPrecondition, "Cluster '%s' is terminated.", clusterID)
	}

	if err := validateGroupCounts(groups, 0); err != nil {
		return nil, nil, err
	}

	now := s.clock.Now().UTC()
	ids := make([]string, 0, len(groups))

	for _, cfg := range groups {
		g := s.buildGroup(c, &cfg, now)
		c.InstanceGroups = append(c.InstanceGroups, g)
		ids = append(ids, g.ID)
	}

	s.saveCluster(c)

	return copyCluster(c), ids, nil
}

// ModifyInstanceGroups resizes and reconfigures driver.Instance groups by id
// (ModifyInstanceGroups).
func (s *Mock) ModifyInstanceGroups(_ context.Context, configs []driver.InstanceGroupModifyInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.validateModifyInstanceGroups(configs); err != nil {
		return err
	}

	now := s.clock.Now().UTC()

	for _, cfg := range configs {
		if cfg.InstanceCount == nil && cfg.Configurations == nil {
			continue
		}

		g, ok := s.groups.Get(deref(cfg.InstanceGroupID))
		if !ok {
			continue
		}

		g = copyGroup(g)

		c := s.clusterOf(g.ID)
		replaceGroup(c, g)

		if cfg.InstanceCount != nil {
			g.Requested = *cfg.InstanceCount
			g.Running = *cfg.InstanceCount
		}

		reconfigure(g, &cfg)

		if c != nil {
			s.fillInstances(c, g, now)
			s.saveCluster(c)
		} else {
			s.groups.Set(g.ID, g)
		}
	}

	return nil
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

		if err := validateReconfigurationType(cfg.ReconfigurationType); err != nil {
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
		for _, g := range c.InstanceGroups {
			if g.ID == groupID {
				return copyCluster(c)
			}
		}
	}

	return nil
}

// ListInstanceGroups returns a driver.Cluster's driver.Instance groups (ListInstanceGroups).
func (s *Mock) ListInstanceGroups(_ context.Context, clusterID string) ([]*driver.InstanceGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	out := make([]*driver.InstanceGroup, 0, len(c.InstanceGroups))
	for _, g := range c.InstanceGroups {
		out = append(out, copyGroup(g))
	}

	return out, nil
}

// ListInstances returns a driver.Cluster's instances, filtered by group id/type and
// state (ListInstances).
func (s *Mock) ListInstances(_ context.Context, clusterID string, f driver.InstanceFilter) ([]*driver.Instance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.clusters.Get(clusterID)
	if !ok {
		return nil, notFound(clusterID)
	}

	var out []*driver.Instance

	for _, g := range c.InstanceGroups {
		if !matchesGroup(f, g) {
			continue
		}

		for _, inst := range g.Instances {
			if matchesInstance(f, inst) {
				out = append(out, copyInstance(inst))
			}
		}
	}

	return out, nil
}

// ListBootstrapActions returns a driver.Cluster's bootstrap actions (ListBootstrapActions).
func (s *Mock) ListBootstrapActions(_ context.Context, clusterID string) ([]driver.BootstrapAction, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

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
		return "TASK"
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

func replaceGroup(c *driver.Cluster, g *driver.InstanceGroup) {
	if c == nil {
		return
	}

	for i, group := range c.InstanceGroups {
		if group.ID == g.ID {
			c.InstanceGroups[i] = g
			return
		}
	}
}
