package emr

import "github.com/stackshy/cloudemu/v2/services/emr/driver"

type step = driver.Step
type cluster = driver.Cluster
type instanceGroup = driver.InstanceGroup
type instance = driver.Instance
type bootstrapAction = driver.BootstrapAction
type runJobFlowInput = driver.RunJobFlowInput
type instanceGroupConfigInput = driver.InstanceGroupConfigInput
type tagInput = driver.TagInput
type stepConfig = driver.StepConfig
type instanceGroupModifyInput = driver.InstanceGroupModifyInput
type autoTerminationPolicy = driver.AutoTerminationPolicy
type clusterFilter = driver.ClusterFilter
type stepFilter = driver.StepFilter
type instanceFilter = driver.InstanceFilter
type cancelStepsInfoWire = driver.CancelStepsInfo
type securityConfigurationSummaryWire = driver.SecurityConfigurationSummary
type ClusterFlags = driver.ClusterFlags
