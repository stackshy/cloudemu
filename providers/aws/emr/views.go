package emr

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// viewCluster returns the copy of a cluster handed to callers, with
// NormalizedInstanceHours worked out for now.
func viewCluster(c *driver.Cluster, now time.Time) *driver.Cluster {
	v := copyCluster(c)
	v.NormalizedInstanceHours = normalizedInstanceHours(c, now)

	// A cluster has no master node to name until its instances are launched.
	if v.State == stateStarting {
		v.MasterPublicDNS = ""
	}

	for _, g := range v.InstanceGroups {
		describeGroup(g)
	}

	for _, f := range v.InstanceFleets {
		describeFleet(f)
	}

	return v
}

// autoScalingAttached is the state of a stored scaling policy.
const autoScalingAttached = "ATTACHED"

// viewGroup returns the copy of an instance group handed to callers.
func viewGroup(g *driver.InstanceGroup) *driver.InstanceGroup {
	return describeGroup(copyGroup(g))
}

// describeGroup fills in the members of a group that are worked out on a read.
// A reconfiguration applies at once, so the last applied one is the current one.
func describeGroup(g *driver.InstanceGroup) *driver.InstanceGroup {
	g.EbsBlockDevices = blockDevices(g.EbsConfiguration)
	g.LastAppliedConfigurations = copyConfigurations(g.Configurations)
	g.LastAppliedConfigurationsVersion = g.ConfigurationsVersion

	if g.AutoScaling != nil {
		g.AutoScalingState = autoScalingAttached
	}

	return g
}

// describeFleet fills in the members of a fleet that are worked out on a read.
func describeFleet(f *driver.InstanceFleet) *driver.InstanceFleet {
	for i := range f.InstanceTypeConfigs {
		t := &f.InstanceTypeConfigs[i]
		t.EbsBlockDevices = blockDevices(t.EbsConfiguration)
	}

	return f
}

// ebsDeviceLetters names the devices of an instance's volumes, /dev/sdb to
// /dev/sdz. Further volumes are not listed.
const ebsDeviceLetters = "bcdefghijklmnopqrstuvwxyz"

// blockDevices expands an EbsConfiguration into one device per volume. An entry
// without VolumesPerInstance is one volume.
func blockDevices(in *driver.EbsConfiguration) []driver.EbsBlockDevice {
	if in == nil {
		return nil
	}

	var out []driver.EbsBlockDevice

	for i := range in.EbsBlockDeviceConfigs {
		cfg := &in.EbsBlockDeviceConfigs[i]

		count := 1
		if cfg.VolumesPerInstance != nil {
			count = int(*cfg.VolumesPerInstance)
		}

		for ; count > 0 && len(out) < len(ebsDeviceLetters); count-- {
			out = append(out, driver.EbsBlockDevice{
				Device:              "/dev/sd" + ebsDeviceLetters[len(out):len(out)+1],
				VolumeSpecification: clonePtr(cfg.VolumeSpecification),
			})
		}
	}

	return out
}

// normalizedInstanceHours is the m1.small-equivalent hours the cluster has
// used: for every node, its hours up rounded up to the next full hour, times
// the EC2 normalization factor of its size.
func normalizedInstanceHours(c *driver.Cluster, now time.Time) int32 {
	total := c.RetiredInstanceHours

	for _, inst := range allInstances(c) {
		total += nodeHours(c, inst, now)
	}

	return int32(min(math.Round(total), math.MaxInt32))
}

func nodeHours(c *driver.Cluster, inst *driver.Instance, now time.Time) float64 {
	if inst.State != nodeRunning && inst.State != nodeTerminated {
		return 0
	}

	start, end := inst.Created, now
	if inst.Ready != nil {
		start = *inst.Ready
	} else if inst.State == nodeTerminated {
		return 0 // the cluster ended before the node came up
	}

	switch {
	case inst.End != nil:
		end = *inst.End
	case c.End != nil:
		end = *c.End
	}

	if !end.After(start) {
		return 0
	}

	return math.Ceil(end.Sub(start).Hours()) * sizeFactor(inst.InstanceType)
}

// EC2 normalization factors relative to a small instance.
const (
	factorNano   = 0.25
	factorMicro  = 0.5
	factorSmall  = 1
	factorMedium = 2
	factorLarge  = 4
	factorXlarge = 8
)

// sizeFactor returns the normalization factor of an instance type, or 0 when
// its size has no published one (a bare "metal").
func sizeFactor(instanceType string) float64 {
	_, size, _ := strings.Cut(instanceType, ".")

	switch size {
	case "nano":
		return factorNano
	case "micro":
		return factorMicro
	case "small":
		return factorSmall
	case "medium":
		return factorMedium
	case "large":
		return factorLarge
	case "xlarge":
		return factorXlarge
	}

	size = strings.TrimPrefix(size, "metal-")
	size = strings.TrimSuffix(strings.TrimSuffix(size, "xlarge"), "xl")

	n, err := strconv.Atoi(size)
	if err != nil {
		return 0
	}

	return float64(n * factorXlarge)
}

func allInstances(c *driver.Cluster) []*driver.Instance {
	var out []*driver.Instance

	for _, g := range c.InstanceGroups {
		out = append(out, g.Instances...)
	}

	for _, f := range c.InstanceFleets {
		out = append(out, f.Instances...)
	}

	return out
}
