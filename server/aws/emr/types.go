package emr

import (
	"time"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// describeClusterInput mirrors the SDK DescribeClusterInput.
type describeClusterInput struct {
	ClusterID *string `json:"ClusterId"`
}

// listClustersInput mirrors the read members of the SDK ListClustersInput.
type listClustersInput struct {
	ClusterStates []string `json:"ClusterStates"`
	CreatedAfter  *float64 `json:"CreatedAfter"`
	CreatedBefore *float64 `json:"CreatedBefore"`
}

// terminateJobFlowsInput mirrors the SDK TerminateJobFlowsInput.
type terminateJobFlowsInput struct {
	JobFlowIDs []string `json:"JobFlowIds"`
}

// setTerminationProtectionInput mirrors the SDK SetTerminationProtectionInput.
type setTerminationProtectionInput struct {
	JobFlowIDs           []string `json:"JobFlowIds"`
	TerminationProtected *bool    `json:"TerminationProtected"`
}

// setVisibleToAllUsersInput mirrors the SDK SetVisibleToAllUsersInput.
type setVisibleToAllUsersInput struct {
	JobFlowIDs        []string `json:"JobFlowIds"`
	VisibleToAllUsers *bool    `json:"VisibleToAllUsers"`
}

// setKeepJobFlowAliveInput mirrors the SDK SetKeepJobFlowAliveWhenNoStepsInput.
type setKeepJobFlowAliveInput struct {
	JobFlowIDs                  []string `json:"JobFlowIds"`
	KeepJobFlowAliveWhenNoSteps *bool    `json:"KeepJobFlowAliveWhenNoSteps"`
}

// setUnhealthyNodeReplacementInput mirrors the SDK SetUnhealthyNodeReplacementInput.
type setUnhealthyNodeReplacementInput struct {
	JobFlowIDs               []string `json:"JobFlowIds"`
	UnhealthyNodeReplacement *bool    `json:"UnhealthyNodeReplacement"`
}

// addJobFlowStepsInput mirrors the SDK AddJobFlowStepsInput.
type addJobFlowStepsInput struct {
	JobFlowID *string      `json:"JobFlowId"`
	Steps     []stepConfig `json:"Steps"`
}

// listStepsInput mirrors the read members of the SDK ListStepsInput.
type listStepsInput struct {
	ClusterID  *string  `json:"ClusterId"`
	StepStates []string `json:"StepStates"`
	StepIDs    []string `json:"StepIds"`
}

// describeStepInput mirrors the SDK DescribeStepInput.
type describeStepInput struct {
	ClusterID *string `json:"ClusterId"`
	StepID    *string `json:"StepId"`
}

// cancelStepsInput mirrors the read members of the SDK CancelStepsInput.
type cancelStepsInput struct {
	ClusterID *string  `json:"ClusterId"`
	StepIDs   []string `json:"StepIds"`
}

// addInstanceGroupsInput mirrors the SDK AddInstanceGroupsInput.
type addInstanceGroupsInput struct {
	JobFlowID      *string                    `json:"JobFlowId"`
	InstanceGroups []instanceGroupConfigInput `json:"InstanceGroups"`
}

// modifyInstanceGroupsInput mirrors the SDK ModifyInstanceGroupsInput.
type modifyInstanceGroupsInput struct {
	InstanceGroups []instanceGroupModifyInput `json:"InstanceGroups"`
}

// listInstanceGroupsInput mirrors the SDK ListInstanceGroupsInput.
type listInstanceGroupsInput struct {
	ClusterID *string `json:"ClusterId"`
}

// listInstancesInput mirrors the read members of the SDK ListInstancesInput.
type listInstancesInput struct {
	ClusterID          *string  `json:"ClusterId"`
	InstanceGroupID    *string  `json:"InstanceGroupId"`
	InstanceGroupTypes []string `json:"InstanceGroupTypes"`
	InstanceStates     []string `json:"InstanceStates"`
}

// listBootstrapActionsInput mirrors the SDK ListBootstrapActionsInput.
type listBootstrapActionsInput struct {
	ClusterID *string `json:"ClusterId"`
}

// runJobFlowOutput mirrors the SDK RunJobFlowOutput.
type runJobFlowOutput struct {
	JobFlowID  string `json:"JobFlowId"`
	ClusterArn string `json:"ClusterArn"`
}

// addJobFlowStepsOutput mirrors the SDK AddJobFlowStepsOutput.
type addJobFlowStepsOutput struct {
	StepIDs []string `json:"StepIds"`
}

// describeClusterOutput mirrors the SDK DescribeClusterOutput.
type describeClusterOutput struct {
	Cluster *clusterWire `json:"Cluster"`
}

// listClustersOutput mirrors the SDK ListClustersOutput.
type listClustersOutput struct {
	Clusters []clusterSummaryWire `json:"Clusters"`
}

// listStepsOutput mirrors the SDK ListStepsOutput.
type listStepsOutput struct {
	Steps []stepSummaryWire `json:"Steps"`
}

// describeStepOutput mirrors the SDK DescribeStepOutput.
type describeStepOutput struct {
	Step *stepWire `json:"Step"`
}

// cancelStepsOutput mirrors the SDK CancelStepsOutput.
type cancelStepsOutput struct {
	CancelStepsInfoList []cancelStepsInfoWire `json:"CancelStepsInfoList"`
}

// addInstanceGroupsOutput mirrors the SDK AddInstanceGroupsOutput.
type addInstanceGroupsOutput struct {
	ClusterArn       string   `json:"ClusterArn"`
	JobFlowID        string   `json:"JobFlowId"`
	InstanceGroupIDs []string `json:"InstanceGroupIds"`
}

// listInstanceGroupsOutput mirrors the SDK ListInstanceGroupsOutput.
type listInstanceGroupsOutput struct {
	InstanceGroups []instanceGroupWire `json:"InstanceGroups"`
}

// listInstancesOutput mirrors the SDK ListInstancesOutput.
type listInstancesOutput struct {
	Instances []instanceWire `json:"Instances"`
}

// listBootstrapActionsOutput mirrors the SDK ListBootstrapActionsOutput.
type listBootstrapActionsOutput struct {
	BootstrapActions []commandWire `json:"BootstrapActions"`
}

// instanceGroupWire mirrors the members of the SDK InstanceGroup this handler
// populates.
type instanceGroupWire struct {
	ID                     string     `json:"Id"`
	Name                   string     `json:"Name,omitempty"`
	InstanceGroupType      string     `json:"InstanceGroupType"`
	InstanceType           string     `json:"InstanceType,omitempty"`
	Market                 string     `json:"Market,omitempty"`
	BidPrice               string     `json:"BidPrice,omitempty"`
	RequestedInstanceCount int32      `json:"RequestedInstanceCount"`
	RunningInstanceCount   int32      `json:"RunningInstanceCount"`
	Status                 statusWire `json:"Status"`

	Configurations        []driver.Configuration `json:"Configurations"`
	ConfigurationsVersion int64                  `json:"ConfigurationsVersion"`

	LastSuccessfullyAppliedConfigurations        []driver.Configuration `json:"LastSuccessfullyAppliedConfigurations"`
	LastSuccessfullyAppliedConfigurationsVersion int64                  `json:"LastSuccessfullyAppliedConfigurationsVersion"`
}

// instanceWire mirrors the members of the SDK Instance this handler populates.
type instanceWire struct {
	ID              string     `json:"Id"`
	Ec2InstanceID   string     `json:"Ec2InstanceId"`
	InstanceGroupID string     `json:"InstanceGroupId"`
	InstanceType    string     `json:"InstanceType,omitempty"`
	Market          string     `json:"Market,omitempty"`
	PrivateDNSName  string     `json:"PrivateDnsName,omitempty"`
	PrivateIPAddr   string     `json:"PrivateIpAddress,omitempty"`
	Status          statusWire `json:"Status"`
}

// commandWire mirrors the SDK Command (ListBootstrapActions entries).
type commandWire struct {
	Name       string   `json:"Name,omitempty"`
	ScriptPath string   `json:"ScriptPath,omitempty"`
	Args       []string `json:"Args,omitempty"`
}

// stateChangeReasonWire mirrors the SDK ClusterStateChangeReason /
// StepStateChangeReason.
type stateChangeReasonWire struct {
	Code    string `json:"Code,omitempty"`
	Message string `json:"Message,omitempty"`
}

// timelineWire mirrors the SDK ClusterTimeline. Times are epoch seconds, the
// AWS JSON default timestamp encoding.
type timelineWire struct {
	CreationDateTime *float64 `json:"CreationDateTime,omitempty"`
	ReadyDateTime    *float64 `json:"ReadyDateTime,omitempty"`
	EndDateTime      *float64 `json:"EndDateTime,omitempty"`
}

// statusWire mirrors the SDK ClusterStatus.
type statusWire struct {
	State             string                 `json:"State"`
	StateChangeReason *stateChangeReasonWire `json:"StateChangeReason,omitempty"`
	Timeline          *timelineWire          `json:"Timeline,omitempty"`
}

// ec2AttributesWire mirrors the read members of the SDK Ec2InstanceAttributes.
type ec2AttributesWire struct {
	Ec2SubnetID        string `json:"Ec2SubnetId,omitempty"`
	Ec2KeyName         string `json:"Ec2KeyName,omitempty"`
	IamInstanceProfile string `json:"IamInstanceProfile,omitempty"`
}

// applicationWire mirrors the SDK Application on the response path.
type applicationWire struct {
	Name    string   `json:"Name,omitempty"`
	Version string   `json:"Version,omitempty"`
	Args    []string `json:"Args,omitempty"`
}

// tagWire mirrors the SDK Tag on the response path.
type tagWire struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// clusterWire mirrors the members of the SDK Cluster this handler populates.
type clusterWire struct {
	ID                       string             `json:"Id"`
	Name                     string             `json:"Name"`
	ClusterArn               string             `json:"ClusterArn"`
	ReleaseLabel             string             `json:"ReleaseLabel,omitempty"`
	LogURI                   string             `json:"LogUri,omitempty"`
	ServiceRole              string             `json:"ServiceRole,omitempty"`
	SecurityConfiguration    string             `json:"SecurityConfiguration,omitempty"`
	MasterPublicDNSName      string             `json:"MasterPublicDnsName,omitempty"`
	Status                   statusWire         `json:"Status"`
	Ec2InstanceAttributes    *ec2AttributesWire `json:"Ec2InstanceAttributes,omitempty"`
	InstanceCollectionType   string             `json:"InstanceCollectionType,omitempty"`
	AutoTerminate            bool               `json:"AutoTerminate"`
	TerminationProtected     bool               `json:"TerminationProtected"`
	VisibleToAllUsers        bool               `json:"VisibleToAllUsers"`
	UnhealthyNodeReplacement bool               `json:"UnhealthyNodeReplacement"`
	NormalizedInstanceHours  int32              `json:"NormalizedInstanceHours"`
	StepConcurrencyLevel     int32              `json:"StepConcurrencyLevel"`
	Applications             []applicationWire  `json:"Applications,omitempty"`
	Tags                     []tagWire          `json:"Tags,omitempty"`

	Configurations []driver.Configuration `json:"Configurations,omitempty"`
}

// clusterSummaryWire mirrors the SDK ClusterSummary.
type clusterSummaryWire struct {
	ID                      string     `json:"Id"`
	Name                    string     `json:"Name"`
	ClusterArn              string     `json:"ClusterArn"`
	Status                  statusWire `json:"Status"`
	NormalizedInstanceHours int32      `json:"NormalizedInstanceHours"`
}

// hadoopStepConfigWire mirrors the SDK HadoopStepConfig (the response step config).
type hadoopStepConfigWire struct {
	Jar        string            `json:"Jar,omitempty"`
	MainClass  string            `json:"MainClass,omitempty"`
	Args       []string          `json:"Args,omitempty"`
	Properties map[string]string `json:"Properties,omitempty"`
}

// stepStatusWire mirrors the SDK StepStatus.
type stepStatusWire struct {
	State             string                 `json:"State"`
	StateChangeReason *stateChangeReasonWire `json:"StateChangeReason,omitempty"`
	Timeline          *stepTimelineWire      `json:"Timeline,omitempty"`
}

// stepTimelineWire mirrors the SDK StepTimeline.
type stepTimelineWire struct {
	CreationDateTime *float64 `json:"CreationDateTime,omitempty"`
	StartDateTime    *float64 `json:"StartDateTime,omitempty"`
	EndDateTime      *float64 `json:"EndDateTime,omitempty"`
}

// stepWire mirrors the members of the SDK Step this handler populates.
type stepWire struct {
	ID              string                `json:"Id"`
	Name            string                `json:"Name"`
	Config          *hadoopStepConfigWire `json:"Config,omitempty"`
	ActionOnFailure string                `json:"ActionOnFailure,omitempty"`
	Status          stepStatusWire        `json:"Status"`
}

// stepSummaryWire mirrors the SDK StepSummary.
type stepSummaryWire struct {
	ID              string                `json:"Id"`
	Name            string                `json:"Name"`
	Config          *hadoopStepConfigWire `json:"Config,omitempty"`
	ActionOnFailure string                `json:"ActionOnFailure,omitempty"`
	Status          stepStatusWire        `json:"Status"`
}

// toInstanceGroupWire renders an instance group as its ListInstanceGroups wire
// view. A reconfiguration applies at once, so the last applied one is the current one.
func toInstanceGroupWire(g *instanceGroup) instanceGroupWire {
	configurations := g.Configurations
	if configurations == nil {
		configurations = []driver.Configuration{} // EMR sends an empty list, not null
	}

	return instanceGroupWire{
		ID:                     g.ID,
		Name:                   g.Name,
		InstanceGroupType:      g.GroupType,
		InstanceType:           g.InstanceType,
		Market:                 g.Market,
		BidPrice:               g.BidPrice,
		RequestedInstanceCount: g.Requested,
		RunningInstanceCount:   g.Running,
		Status: statusWire{
			State:    g.State,
			Timeline: &timelineWire{CreationDateTime: epoch(g.Created), ReadyDateTime: epoch(g.Created)},
		},
		Configurations:                               configurations,
		ConfigurationsVersion:                        g.ConfigurationsVersion,
		LastSuccessfullyAppliedConfigurations:        configurations,
		LastSuccessfullyAppliedConfigurationsVersion: g.ConfigurationsVersion,
	}
}

// toInstanceWire renders an instance as its ListInstances wire view.
func toInstanceWire(inst *instance) instanceWire {
	return instanceWire{
		ID:              inst.ID,
		Ec2InstanceID:   inst.Ec2InstanceID,
		InstanceGroupID: inst.GroupID,
		InstanceType:    inst.InstanceType,
		Market:          inst.Market,
		PrivateDNSName:  inst.PrivateDNS,
		PrivateIPAddr:   inst.PrivateIP,
		Status: statusWire{
			State:    inst.State,
			Timeline: &timelineWire{CreationDateTime: epoch(inst.Created), ReadyDateTime: epoch(inst.Created)},
		},
	}
}

// toClusterWire renders a cluster as its DescribeCluster wire view.
func toClusterWire(c *cluster) *clusterWire {
	out := &clusterWire{
		ID:                       c.ID,
		Name:                     c.Name,
		ClusterArn:               c.ARN,
		ReleaseLabel:             c.ReleaseLabel,
		LogURI:                   c.LogURI,
		ServiceRole:              c.ServiceRole,
		SecurityConfiguration:    c.SecurityConfiguration,
		MasterPublicDNSName:      c.MasterPublicDNS,
		Status:                   toStatusWire(c),
		InstanceCollectionType:   "INSTANCE_GROUP",
		AutoTerminate:            c.AutoTerminate,
		TerminationProtected:     c.TerminationProtected,
		VisibleToAllUsers:        c.VisibleToAll,
		UnhealthyNodeReplacement: c.UnhealthyNodeReplacement,
		NormalizedInstanceHours:  0,
		StepConcurrencyLevel:     c.StepConcurrency,
		Configurations:           c.Configurations,
	}

	if c.Ec2SubnetID != "" || c.Ec2KeyName != "" || c.JobFlowRole != "" {
		out.Ec2InstanceAttributes = &ec2AttributesWire{
			Ec2SubnetID:        c.Ec2SubnetID,
			Ec2KeyName:         c.Ec2KeyName,
			IamInstanceProfile: c.JobFlowRole,
		}
	}

	for _, a := range c.Applications {
		out.Applications = append(out.Applications, applicationWire{Name: a.Name, Version: a.Version, Args: a.Args})
	}

	for _, t := range c.Tags {
		out.Tags = append(out.Tags, tagWire{Key: t.Key, Value: t.Value})
	}

	return out
}

// toClusterSummaryWire renders a cluster as its ListClusters wire view.
func toClusterSummaryWire(c *cluster) clusterSummaryWire {
	return clusterSummaryWire{
		ID:                      c.ID,
		Name:                    c.Name,
		ClusterArn:              c.ARN,
		Status:                  toStatusWire(c),
		NormalizedInstanceHours: 0,
	}
}

// toStatusWire renders a cluster's ClusterStatus (state + reason + timeline).
func toStatusWire(c *cluster) statusWire {
	st := statusWire{
		State:    c.State,
		Timeline: &timelineWire{CreationDateTime: epoch(c.Creation), ReadyDateTime: epoch(c.Ready)},
	}

	if c.End != nil {
		st.Timeline.EndDateTime = epoch(*c.End)
	}

	if c.StateChangeCode != "" || c.StateChangeMessage != "" {
		st.StateChangeReason = &stateChangeReasonWire{Code: c.StateChangeCode, Message: c.StateChangeMessage}
	}

	return st
}

// toStepWire renders a step as its DescribeStep wire view.
func toStepWire(st *step) *stepWire {
	return &stepWire{
		ID:              st.ID,
		Name:            st.Name,
		Config:          toStepConfigWire(st),
		ActionOnFailure: st.ActionOnFailure,
		Status:          toStepStatusWire(st),
	}
}

// toStepSummaryWire renders a step as its ListSteps wire view.
func toStepSummaryWire(st *step) stepSummaryWire {
	return stepSummaryWire{
		ID:              st.ID,
		Name:            st.Name,
		Config:          toStepConfigWire(st),
		ActionOnFailure: st.ActionOnFailure,
		Status:          toStepStatusWire(st),
	}
}

// toStepConfigWire renders a step's HadoopStepConfig, or nil when it carries no jar.
func toStepConfigWire(st *step) *hadoopStepConfigWire {
	if st.Jar == "" && st.MainClass == "" && len(st.Args) == 0 && len(st.Properties) == 0 {
		return nil
	}

	cfg := &hadoopStepConfigWire{Jar: st.Jar, MainClass: st.MainClass, Args: st.Args}

	if len(st.Properties) > 0 {
		cfg.Properties = make(map[string]string, len(st.Properties))
		for _, p := range st.Properties {
			cfg.Properties[p.Key] = p.Value
		}
	}

	return cfg
}

// toStepStatusWire renders a step's StepStatus (state + collapsed timeline).
func toStepStatusWire(st *step) stepStatusWire {
	return stepStatusWire{
		State: st.State,
		Timeline: &stepTimelineWire{
			CreationDateTime: epoch(st.Submitted),
			StartDateTime:    epoch(st.Submitted),
			EndDateTime:      epoch(st.Submitted),
		},
	}
}

// deref returns the pointed-to string, or "" for a nil pointer.
func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// derefBool returns the pointed-to bool, or false for a nil pointer.
func derefBool(b *bool) bool {
	if b == nil {
		return false
	}

	return *b
}

// epoch converts a time to a pointer to its epoch-seconds value (the AWS JSON
// default timestamp encoding).
func epoch(t time.Time) *float64 {
	secs := float64(t.UnixNano()) / float64(time.Second)

	return &secs
}
