package spanner

import (
	"math"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// The limits and target ranges come from the AutoscalingConfig REST reference.

const (
	minCPUTarget     = 10
	maxCPUTarget     = 90
	minStorageTarget = 10
	maxStorageTarget = 99

	autoscalingMask = "autoscalingconfig"
)

func invalidAutoscaling(msg string) error {
	return cerrors.New(cerrors.InvalidArgument, "invalid autoscaling_config: "+msg)
}

func cloneAutoscaling(in *spdriver.AutoscalingConfig) *spdriver.AutoscalingConfig {
	if in == nil {
		return nil
	}

	out := *in
	out.Asymmetric = slices.Clone(in.Asymmetric)

	for i := range out.Asymmetric {
		if o := out.Asymmetric[i].Overrides; o != nil {
			overrides := *o

			if o.Limits != nil {
				limits := *o.Limits
				overrides.Limits = &limits
			}

			out.Asymmetric[i].Overrides = &overrides
		}
	}

	return &out
}

// limitUnits converts one bound, given in exactly one of nodes or processing
// units, to processing units.
func limitUnits(bound string, nodes, units int64) (int64, error) {
	const perNode = spdriver.ProcessingUnitsPerNode

	switch {
	case (nodes == 0) == (units == 0):
		return 0, invalidAutoscaling("set exactly one of " + bound + "_nodes or " + bound + "_processing_units")
	case nodes < 0 || nodes > math.MaxInt32 || units < 0 || units > math.MaxInt32:
		return 0, invalidAutoscaling(bound + " limit is out of range")
	case units%perNode != 0:
		return 0, invalidAutoscaling(bound + "_processing_units must be a multiple of 1000")
	default:
		return nodes*perNode + units, nil
	}
}

// limitRange returns the minimum and maximum of l in processing units.
func limitRange(l *spdriver.AutoscalingLimits) (minUnits, maxUnits int64, err error) {
	if minUnits, err = limitUnits("min", l.MinNodes, l.MinProcessingUnits); err != nil {
		return 0, 0, err
	}

	if maxUnits, err = limitUnits("max", l.MaxNodes, l.MaxProcessingUnits); err != nil {
		return 0, 0, err
	}

	if maxUnits < minUnits {
		return 0, 0, invalidAutoscaling("the maximum limit is below the minimum")
	}

	return minUnits, maxUnits, nil
}

// checkCPUTarget allows 0, which turns that signal off.
func checkCPUTarget(field string, v int64) error {
	if v != 0 && (v < minCPUTarget || v > maxCPUTarget) {
		return invalidAutoscaling(field + " must be between 10 and 90")
	}

	return nil
}

func checkTargets(t spdriver.AutoscalingTargets) error {
	if t.Storage < minStorageTarget || t.Storage > maxStorageTarget {
		return invalidAutoscaling("storage_utilization_percent must be between 10 and 99")
	}

	if err := checkCPUTarget("high_priority_cpu_utilization_percent", t.HighPriorityCPU); err != nil {
		return err
	}

	return checkCPUTarget("total_cpu_utilization_percent", t.TotalCPU)
}

func checkOverrides(o *spdriver.AutoscalingOverrides) error {
	if o.Limits != nil {
		if _, _, err := limitRange(o.Limits); err != nil {
			return err
		}
	}

	switch {
	case o.DisableHighPriorityCPU && o.DisableTotalCPU:
		return invalidAutoscaling("high priority and total CPU autoscaling cannot both be disabled")
	case o.DisableHighPriorityCPU && o.HighPriorityCPU != 0, o.DisableTotalCPU && o.TotalCPU != 0:
		return invalidAutoscaling("a disabled CPU signal cannot have a target")
	}

	if err := checkCPUTarget("high_priority_cpu_utilization_percent", o.HighPriorityCPU); err != nil {
		return err
	}

	return checkCPUTarget("total_cpu_utilization_percent", o.TotalCPU)
}

// checkAsymmetric allows one option per read-only replica location of config.
func checkAsymmetric(options []spdriver.AsymmetricAutoscalingOption, config string) error {
	project, _, _ := strings.Cut(strings.TrimPrefix(config, "projects/"), "/")
	readOnly := map[string]bool{}

	for _, c := range instanceConfigs(project) {
		if c.Name != config {
			continue
		}

		for _, r := range c.Replicas {
			if r.Type == replicaReadOnly {
				readOnly[r.Location] = true
			}
		}
	}

	for _, o := range options {
		if !readOnly[o.Location] {
			return invalidAutoscaling("replica selection " + o.Location + " is not a read-only replica, or is selected twice")
		}

		delete(readOnly, o.Location)

		if o.Overrides != nil {
			if err := checkOverrides(o.Overrides); err != nil {
				return err
			}
		}
	}

	return nil
}

// autoscale validates inst.Autoscaling and keeps the instance's capacity, which
// is output only under autoscaling, inside its limits. The emulator has no load,
// so capacity starts at the minimum.
func autoscale(inst *spdriver.Instance) error {
	a := inst.Autoscaling
	if a == nil {
		return nil
	}

	minUnits, maxUnits, err := limitRange(&a.Limits)
	if err != nil {
		return err
	}

	if err := checkTargets(a.Targets); err != nil {
		return err
	}

	if err := checkAsymmetric(a.Asymmetric, inst.Config); err != nil {
		return err
	}

	inst.ProcessingUnits = min(max(inst.ProcessingUnits, minUnits), maxUnits)
	inst.NodeCount = inst.ProcessingUnits / spdriver.ProcessingUnitsPerNode

	return nil
}

// applyAutoscalingUpdate writes the autoscaling fields named in mask: the whole
// config, or the sub-fields a mask such as
// autoscalingConfig.autoscalingLimits.maxNodes picks out.
func applyAutoscalingUpdate(inst *spdriver.Instance, in *spdriver.AutoscalingConfig, mask []string) error {
	if maskHas(mask, autoscalingMask) {
		inst.Autoscaling = cloneAutoscaling(in)
		return nil
	}

	for _, path := range mask {
		field, ok := strings.CutPrefix(path, autoscalingMask+".")
		if !ok {
			continue
		}

		if inst.Autoscaling == nil || in == nil {
			return invalidAutoscaling("cannot update " + path + " without a current and a new config")
		}

		out := cloneAutoscaling(inst.Autoscaling)
		if err := copyAutoscalingField(out, cloneAutoscaling(in), field); err != nil {
			return err
		}

		inst.Autoscaling = out
	}

	return nil
}

func copyAutoscalingField(dst, src *spdriver.AutoscalingConfig, field string) error {
	switch field {
	case "autoscalinglimits":
		dst.Limits = src.Limits
	case "autoscalingtargets":
		dst.Targets = src.Targets
	case "asymmetricautoscalingoptions":
		dst.Asymmetric = src.Asymmetric
	case "autoscalinglimits.minnodes":
		dst.Limits.MinNodes = src.Limits.MinNodes
	case "autoscalinglimits.maxnodes":
		dst.Limits.MaxNodes = src.Limits.MaxNodes
	case "autoscalinglimits.minprocessingunits":
		dst.Limits.MinProcessingUnits = src.Limits.MinProcessingUnits
	case "autoscalinglimits.maxprocessingunits":
		dst.Limits.MaxProcessingUnits = src.Limits.MaxProcessingUnits
	default:
		return copyAutoscalingTarget(&dst.Targets, src.Targets, field)
	}

	return nil
}

func copyAutoscalingTarget(dst *spdriver.AutoscalingTargets, src spdriver.AutoscalingTargets, field string) error {
	switch field {
	case "autoscalingtargets.highprioritycpuutilizationpercent":
		dst.HighPriorityCPU = src.HighPriorityCPU
	case "autoscalingtargets.totalcpuutilizationpercent":
		dst.TotalCPU = src.TotalCPU
	case "autoscalingtargets.storageutilizationpercent":
		dst.Storage = src.Storage
	default:
		return invalidAutoscaling("unknown field mask path " + field)
	}

	return nil
}
