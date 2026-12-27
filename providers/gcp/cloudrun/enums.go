package cloudrun

import (
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

// enumType is an enum of the Cloud Run v2 API: its proto name and its values.
// The first value is the UNSPECIFIED one, which means the same as no value.
type enumType struct {
	name   string
	values []string
}

const runTypePrefix = "google.cloud.run.v2."

func ingressEnum() enumType {
	return enumType{runTypePrefix + "IngressTraffic", []string{
		"INGRESS_TRAFFIC_UNSPECIFIED", ingressDefault, "INGRESS_TRAFFIC_INTERNAL_ONLY",
		"INGRESS_TRAFFIC_INTERNAL_LOAD_BALANCER", "INGRESS_TRAFFIC_NONE",
	}}
}

func launchStageEnum() enumType {
	return enumType{"google.api.LaunchStage", []string{
		"LAUNCH_STAGE_UNSPECIFIED", "UNIMPLEMENTED", "PRELAUNCH", "EARLY_ACCESS", "ALPHA", "BETA", launchStageGA,
		"DEPRECATED",
	}}
}

func execEnvEnum() enumType {
	return enumType{runTypePrefix + "ExecutionEnvironment", []string{
		"EXECUTION_ENVIRONMENT_UNSPECIFIED", "EXECUTION_ENVIRONMENT_GEN1", gen2,
	}}
}

func egressEnum() enumType {
	return enumType{runTypePrefix + "VpcAccess.VpcEgress", []string{
		"VPC_EGRESS_UNSPECIFIED", "ALL_TRAFFIC", "PRIVATE_RANGES_ONLY",
	}}
}

func trafficTypeEnum() enumType {
	return enumType{runTypePrefix + "TrafficTargetAllocationType", []string{
		"TRAFFIC_TARGET_ALLOCATION_TYPE_UNSPECIFIED", trafficTypeLatest, trafficTypeRevision,
	}}
}

// check rejects a value of field that the enum does not have, and clears the
// UNSPECIFIED one.
func (e enumType) check(field string, value *string) error {
	switch {
	case *value == e.values[0]:
		*value = ""
	case *value != "" && !slices.Contains(e.values, *value):
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value at '%s' (type.googleapis.com/%s), %q", field, e.name, *value)
	}

	return nil
}

// checkServiceEnums checks every enum of cfg. It replaces what it changes, so
// the slices and pointers of the caller stay as they are.
func checkServiceEnums(cfg *driver.ServiceConfig) error {
	if err := ingressEnum().check("service.ingress", &cfg.Ingress); err != nil {
		return err
	}

	if err := launchStageEnum().check("service.launch_stage", &cfg.LaunchStage); err != nil {
		return err
	}

	cfg.Traffic = cloneTraffic(cfg.Traffic)

	for i := range cfg.Traffic {
		if err := trafficTypeEnum().check("service.traffic["+strconv.Itoa(i)+"].type", &cfg.Traffic[i].Type); err != nil {
			return err
		}
	}

	return checkTemplateEnums("service.template", &cfg.ExecutionEnvironment, &cfg.VPCAccess)
}

// checkJobEnums is checkServiceEnums for a job.
func checkJobEnums(cfg *driver.JobConfig) error {
	if err := launchStageEnum().check("job.launch_stage", &cfg.LaunchStage); err != nil {
		return err
	}

	return checkTemplateEnums("job.template.template", &cfg.ExecutionEnvironment, &cfg.VPCAccess)
}

func checkTemplateEnums(at string, execEnv *string, vpc **driver.VpcAccess) error {
	if err := execEnvEnum().check(at+".execution_environment", execEnv); err != nil {
		return err
	}

	if *vpc == nil {
		return nil
	}

	*vpc = cloneVPCAccess(*vpc)

	return egressEnum().check(at+".vpc_access.egress", &(*vpc).Egress)
}
