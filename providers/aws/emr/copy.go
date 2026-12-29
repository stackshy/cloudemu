package emr

import (
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func copyPointer[T any](p *T) *T {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}
func copyStep(s *driver.Step) *driver.Step {
	v := *s
	v.Args = slices.Clone(s.Args)
	v.Properties = slices.Clone(s.Properties)

	return &v
}
func copyInstance(s *driver.Instance) *driver.Instance { v := *s; return &v }
func copyGroup(s *driver.InstanceGroup) *driver.InstanceGroup {
	v := *s
	v.Configurations = copyConfigurations(s.Configurations)
	v.Instances = slices.Clone(s.Instances)

	for i, inst := range v.Instances {
		v.Instances[i] = copyInstance(inst)
	}

	return &v
}
func copyBootstrap(s driver.BootstrapAction) driver.BootstrapAction {
	s.Args = slices.Clone(s.Args)
	return s
}
func copyConfigurations(in []driver.Configuration) []driver.Configuration {
	out := slices.Clone(in)
	for i := range out {
		out[i].Properties = maps.Clone(in[i].Properties)
		out[i].Configurations = copyConfigurations(in[i].Configurations)
	}

	return out
}
func copyCluster(s *driver.Cluster) *driver.Cluster {
	v := *s
	v.End = copyPointer(s.End)
	v.IdleTimeout = copyPointer(s.IdleTimeout)
	v.Tags = slices.Clone(s.Tags)
	v.Configurations = copyConfigurations(s.Configurations)
	v.Applications = slices.Clone(s.Applications)

	for i := range v.Applications {
		v.Applications[i].Args = slices.Clone(s.Applications[i].Args)
	}

	v.Steps = slices.Clone(s.Steps)
	for i, st := range v.Steps {
		v.Steps[i] = copyStep(st)
	}

	v.InstanceGroups = slices.Clone(s.InstanceGroups)
	for i, g := range v.InstanceGroups {
		v.InstanceGroups[i] = copyGroup(g)
	}

	v.BootstrapActions = slices.Clone(s.BootstrapActions)
	for i, b := range v.BootstrapActions {
		v.BootstrapActions[i] = copyBootstrap(b)
	}

	return &v
}

// clusterCopy is called while the provider mutex is held.
func (s *Mock) clusterCopy(id string) (*driver.Cluster, bool) {
	c, ok := s.clusters.Get(id)
	if !ok {
		return nil, false
	}

	return copyCluster(c), true
}

// saveCluster replaces both the driver.Cluster and its group index under the provider mutex.
func (s *Mock) saveCluster(c *driver.Cluster) {
	s.clusters.Set(c.ID, c)

	for _, g := range c.InstanceGroups {
		s.groups.Set(g.ID, copyGroup(g))
	}
}
