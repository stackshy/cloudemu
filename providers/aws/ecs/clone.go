package ecs

import (
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/ecs/driver"
)

// The clone helpers deep-copy every slice field out of a stored record so that
// callers can never mutate internal state through a returned value, and so that
// a reader iterating a clone never races a concurrent copy-on-write Set. They
// mirror the bedrock package's clone-on-read discipline.

// cloneContainerDefs deep-copies a slice of container definitions and every
// nested slice/map/pointer/raw-JSON field so a returned clone never aliases
// stored state.
func cloneContainerDefs(in []driver.ContainerDefinition) []driver.ContainerDefinition {
	if len(in) == 0 {
		return nil
	}

	out := make([]driver.ContainerDefinition, len(in))

	for i := range in {
		cd := in[i]
		cd.PortMappings = append([]driver.PortMapping(nil), cd.PortMappings...)
		cd.Command = append([]string(nil), cd.Command...)
		cd.EntryPoint = append([]string(nil), cd.EntryPoint...)
		cd.Environment = append([]driver.KeyValue(nil), cd.Environment...)
		cd.Secrets = append([]driver.Secret(nil), cd.Secrets...)
		cd.EnvironmentFiles = append([]driver.EnvironmentFile(nil), cd.EnvironmentFiles...)
		cd.DependsOn = append([]driver.ContainerDependency(nil), cd.DependsOn...)
		cd.MountPoints = append([]driver.MountPoint(nil), cd.MountPoints...)
		cd.VolumesFrom = append([]driver.VolumeFrom(nil), cd.VolumesFrom...)
		cd.Ulimits = append([]driver.Ulimit(nil), cd.Ulimits...)
		cd.ResourceRequirements = append([]driver.ResourceRequirement(nil), cd.ResourceRequirements...)
		cd.HealthCheck = cloneHealthCheck(cd.HealthCheck)
		cd.LogConfiguration = cloneLogConfiguration(cd.LogConfiguration)
		cd.LinuxParameters = cloneRaw(cd.LinuxParameters)
		cd.FirelensConfiguration = cloneRaw(cd.FirelensConfiguration)
		out[i] = cd
	}

	return out
}

// cloneHealthCheck returns a fresh copy of a health check, including its Command
// slice, or nil.
func cloneHealthCheck(in *driver.HealthCheck) *driver.HealthCheck {
	if in == nil {
		return nil
	}

	out := *in
	out.Command = append([]string(nil), in.Command...)

	return &out
}

// cloneLogConfiguration returns a fresh copy of a log configuration, including
// its Options map and SecretOptions slice, or nil.
func cloneLogConfiguration(in *driver.LogConfiguration) *driver.LogConfiguration {
	if in == nil {
		return nil
	}

	out := *in
	out.Options = copyStringMap(in.Options)
	out.SecretOptions = append([]driver.Secret(nil), in.SecretOptions...)

	return &out
}

// cloneRaw returns a fresh copy of a raw-JSON passthrough field, or nil.
func cloneRaw(in json.RawMessage) json.RawMessage {
	if in == nil {
		return nil
	}

	return append(json.RawMessage(nil), in...)
}

// copyStringMap returns a fresh copy of a string map, or nil.
func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

// cloneDeploymentConfig deep-copies a deployment configuration, including its
// pointer fields and nested circuit breaker.
func cloneDeploymentConfig(in *driver.DeploymentConfiguration) *driver.DeploymentConfiguration {
	if in == nil {
		return nil
	}

	out := *in
	out.MaximumPercent = cloneIntPtr(in.MaximumPercent)
	out.MinimumHealthyPercent = cloneIntPtr(in.MinimumHealthyPercent)

	if in.DeploymentCircuitBreaker != nil {
		cb := *in.DeploymentCircuitBreaker
		out.DeploymentCircuitBreaker = &cb
	}

	return &out
}

// cloneNetworkConfig deep-copies a network configuration, including its awsvpc
// configuration and that configuration's slices.
func cloneNetworkConfig(in *driver.NetworkConfiguration) *driver.NetworkConfiguration {
	if in == nil || in.AwsVpcConfiguration == nil {
		return in
	}

	vpc := *in.AwsVpcConfiguration
	vpc.Subnets = append([]string(nil), in.AwsVpcConfiguration.Subnets...)
	vpc.SecurityGroups = append([]string(nil), in.AwsVpcConfiguration.SecurityGroups...)

	return &driver.NetworkConfiguration{AwsVpcConfiguration: &vpc}
}

// cloneIntPtr returns a fresh copy of an *int, or nil.
func cloneIntPtr(in *int) *int {
	if in == nil {
		return nil
	}

	v := *in

	return &v
}

func cloneASGProvider(in *driver.AutoScalingGroupProvider) *driver.AutoScalingGroupProvider {
	out := *in
	if in.ManagedScaling != nil {
		out.ManagedScaling = cloneManagedScaling(in.ManagedScaling)
	}

	return &out
}

func cloneManagedScaling(in *driver.ManagedScaling) *driver.ManagedScaling {
	out := *in
	out.TargetCapacity = cloneIntPtr(in.TargetCapacity)
	out.MinimumScalingStepSize = cloneIntPtr(in.MinimumScalingStepSize)
	out.MaximumScalingStepSize = cloneIntPtr(in.MaximumScalingStepSize)
	out.InstanceWarmupPeriod = cloneIntPtr(in.InstanceWarmupPeriod)

	return &out
}

// cloneServiceConnect deep-copies a Service Connect configuration.
func cloneServiceConnect(in *driver.ServiceConnectConfiguration) *driver.ServiceConnectConfiguration {
	if in == nil {
		return nil
	}

	return &driver.ServiceConnectConfiguration{Namespace: in.Namespace, Raw: append([]byte(nil), in.Raw...)}
}
