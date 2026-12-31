package emr

import (
	"encoding/json"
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

// clonePtr deep-copies a request structure through its JSON form. These types
// nest pointers several levels down, and only the members JSON carries matter.
func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}

	raw, err := json.Marshal(p)
	if err != nil {
		return copyPointer(p)
	}

	out := new(T)
	if err := json.Unmarshal(raw, out); err != nil {
		return copyPointer(p)
	}

	return out
}

// cloneSlice deep-copies a list of request structures.
func cloneSlice[T any](in []T) []T {
	if len(in) == 0 {
		return nil
	}

	return *clonePtr(&in)
}
func copyStep(s *driver.Step) *driver.Step {
	v := *s
	v.Args = slices.Clone(s.Args)
	v.Properties = slices.Clone(s.Properties)
	v.Started = copyPointer(s.Started)
	v.Ended = copyPointer(s.Ended)
	v.DueAt = copyPointer(s.DueAt)

	return &v
}
func copyInstance(s *driver.Instance) *driver.Instance {
	v := *s
	v.Ready = copyPointer(s.Ready)
	v.End = copyPointer(s.End)

	return &v
}
func copyInstances(in []*driver.Instance) []*driver.Instance {
	out := slices.Clone(in)
	for i, inst := range out {
		out[i] = copyInstance(inst)
	}

	return out
}
func copyGroup(s *driver.InstanceGroup) *driver.InstanceGroup {
	v := *s
	v.Ready = copyPointer(s.Ready)
	v.End = copyPointer(s.End)
	v.Instances = copyInstances(s.Instances)
	v.Configurations = copyConfigurations(s.Configurations)
	v.EbsConfiguration = clonePtr(s.EbsConfiguration)
	v.AutoScaling = clonePtr(s.AutoScaling)

	return &v
}
func copyFleet(s *driver.InstanceFleet) *driver.InstanceFleet {
	v := *s
	v.Ready = copyPointer(s.Ready)
	v.End = copyPointer(s.End)
	v.Instances = copyInstances(s.Instances)
	v.InstanceTypeConfigs = cloneSlice(s.InstanceTypeConfigs)
	v.LaunchSpecifications = clonePtr(s.LaunchSpecifications)
	v.ResizeSpecifications = clonePtr(s.ResizeSpecifications)

	return &v
}
func copyConfigurations(in []driver.Configuration) []driver.Configuration {
	out := slices.Clone(in)
	for i := range out {
		out[i].Properties = maps.Clone(in[i].Properties)
		out[i].Configurations = copyConfigurations(in[i].Configurations)
	}

	return out
}
func copyOptions(s *driver.ClusterOptions) driver.ClusterOptions {
	v := *s
	v.EbsRootVolumeSize = copyPointer(s.EbsRootVolumeSize)
	v.EbsRootVolumeIops = copyPointer(s.EbsRootVolumeIops)
	v.EbsRootVolumeThroughput = copyPointer(s.EbsRootVolumeThroughput)
	v.ExtendedSupport = copyPointer(s.ExtendedSupport)
	v.SessionEnabled = copyPointer(s.SessionEnabled)
	v.KerberosAttributes = clonePtr(s.KerberosAttributes)
	v.PlacementGroups = slices.Clone(s.PlacementGroups)
	v.MonitoringConfiguration = clonePtr(s.MonitoringConfiguration)
	v.RequestedAvailabilityZones = slices.Clone(s.RequestedAvailabilityZones)
	v.RequestedSubnetIDs = slices.Clone(s.RequestedSubnetIDs)
	v.AdditionalMasterSecurityGroups = slices.Clone(s.AdditionalMasterSecurityGroups)
	v.AdditionalSlaveSecurityGroups = slices.Clone(s.AdditionalSlaveSecurityGroups)

	return v
}
func copyBootstrap(s driver.BootstrapAction) driver.BootstrapAction {
	s.Args = slices.Clone(s.Args)
	return s
}
func copyCluster(s *driver.Cluster) *driver.Cluster {
	v := *s
	v.ClusterOptions = copyOptions(&s.ClusterOptions)
	v.ManagedScaling = clonePtr(s.ManagedScaling)
	v.DueAt = copyPointer(s.DueAt)
	v.RunningSeen = copyPointer(s.RunningSeen)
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

	v.InstanceFleets = slices.Clone(s.InstanceFleets)
	for i, f := range v.InstanceFleets {
		v.InstanceFleets[i] = copyFleet(f)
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
