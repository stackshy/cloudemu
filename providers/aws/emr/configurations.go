package emr

import (
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// ReconfigurationType values of ModifyInstanceGroups.
const (
	reconfigureMerge     = "MERGE"
	reconfigureOverwrite = "OVERWRITE"
)

// reconfigure applies the configurations of a modify request to g and moves it
// to the next configuration version. A request without configurations changes
// nothing.
func reconfigure(g *driver.InstanceGroup, in *driver.InstanceGroupModifyInput) {
	if in.Configurations == nil {
		return
	}

	next := copyConfigurations(in.Configurations)
	if in.ReconfigurationType == reconfigureMerge {
		next = mergeConfigurations(g.Configurations, next)
	}

	g.Configurations = next
	g.ConfigurationsVersion++
}

// mergeConfigurations adds the classifications and properties of add to a copy
// of base. A property in both takes add's value.
func mergeConfigurations(base, add []driver.Configuration) []driver.Configuration {
	out := copyConfigurations(base)

	for _, c := range add {
		i := slices.IndexFunc(out, func(o driver.Configuration) bool { return o.Classification == c.Classification })
		if i < 0 {
			out = append(out, c)
			continue
		}

		if out[i].Properties == nil {
			out[i].Properties = c.Properties
		} else {
			maps.Copy(out[i].Properties, c.Properties)
		}

		out[i].Configurations = mergeConfigurations(out[i].Configurations, c.Configurations)
	}

	return out
}
