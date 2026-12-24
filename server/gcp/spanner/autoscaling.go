package spanner

import (
	sp "google.golang.org/api/spanner/v1"

	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

func fromWireLimits(in *sp.AutoscalingLimits) spdriver.AutoscalingLimits {
	if in == nil {
		return spdriver.AutoscalingLimits{}
	}

	return spdriver.AutoscalingLimits{
		MinNodes: in.MinNodes, MaxNodes: in.MaxNodes,
		MinProcessingUnits: in.MinProcessingUnits, MaxProcessingUnits: in.MaxProcessingUnits,
	}
}

func toWireLimits(in spdriver.AutoscalingLimits) *sp.AutoscalingLimits {
	return &sp.AutoscalingLimits{
		MinNodes: in.MinNodes, MaxNodes: in.MaxNodes,
		MinProcessingUnits: in.MinProcessingUnits, MaxProcessingUnits: in.MaxProcessingUnits,
	}
}

func fromWireAutoscaling(in *sp.AutoscalingConfig) *spdriver.AutoscalingConfig {
	if in == nil {
		return nil
	}

	out := &spdriver.AutoscalingConfig{Limits: fromWireLimits(in.AutoscalingLimits)}
	if t := in.AutoscalingTargets; t != nil {
		out.Targets = spdriver.AutoscalingTargets{
			HighPriorityCPU: t.HighPriorityCpuUtilizationPercent,
			TotalCPU:        t.TotalCpuUtilizationPercent,
			Storage:         t.StorageUtilizationPercent,
		}
	}

	for _, o := range in.AsymmetricAutoscalingOptions {
		if o == nil {
			continue
		}

		option := spdriver.AsymmetricAutoscalingOption{Overrides: fromWireOverrides(o.Overrides)}
		if o.ReplicaSelection != nil {
			option.Location = o.ReplicaSelection.Location
		}

		out.Asymmetric = append(out.Asymmetric, option)
	}

	return out
}

func fromWireOverrides(in *sp.AutoscalingConfigOverrides) *spdriver.AutoscalingOverrides {
	if in == nil {
		return nil
	}

	out := &spdriver.AutoscalingOverrides{
		HighPriorityCPU:        in.AutoscalingTargetHighPriorityCpuUtilizationPercent,
		TotalCPU:               in.AutoscalingTargetTotalCpuUtilizationPercent,
		DisableHighPriorityCPU: in.DisableHighPriorityCpuAutoscaling,
		DisableTotalCPU:        in.DisableTotalCpuAutoscaling,
	}

	if in.AutoscalingLimits != nil {
		limits := fromWireLimits(in.AutoscalingLimits)
		out.Limits = &limits
	}

	return out
}

func toWireOverrides(in *spdriver.AutoscalingOverrides) *sp.AutoscalingConfigOverrides {
	if in == nil {
		return nil
	}

	out := &sp.AutoscalingConfigOverrides{
		AutoscalingTargetHighPriorityCpuUtilizationPercent: in.HighPriorityCPU,
		AutoscalingTargetTotalCpuUtilizationPercent:        in.TotalCPU,
		DisableHighPriorityCpuAutoscaling:                  in.DisableHighPriorityCPU,
		DisableTotalCpuAutoscaling:                         in.DisableTotalCPU,
	}
	if in.Limits != nil {
		out.AutoscalingLimits = toWireLimits(*in.Limits)
	}

	return out
}

func toWireAutoscaling(in *spdriver.AutoscalingConfig) *sp.AutoscalingConfig {
	if in == nil {
		return nil
	}

	out := &sp.AutoscalingConfig{
		AutoscalingLimits: toWireLimits(in.Limits),
		AutoscalingTargets: &sp.AutoscalingTargets{
			HighPriorityCpuUtilizationPercent: in.Targets.HighPriorityCPU,
			TotalCpuUtilizationPercent:        in.Targets.TotalCPU,
			StorageUtilizationPercent:         in.Targets.Storage,
		},
	}

	for _, o := range in.Asymmetric {
		out.AsymmetricAutoscalingOptions = append(out.AsymmetricAutoscalingOptions, &sp.AsymmetricAutoscalingOption{
			ReplicaSelection: &sp.InstanceReplicaSelection{Location: o.Location},
			Overrides:        toWireOverrides(o.Overrides),
		})
	}

	return out
}
