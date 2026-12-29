package emr_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	emrprovider "github.com/stackshy/cloudemu/v2/providers/aws/emr"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newAsyncEMRClient is newEMRClient with asynchronous settling and its clock.
func newAsyncEMRClient(t *testing.T) (*emr.Client, *config.FakeClock) {
	t.Helper()

	return newClockedEMRClient(t, true)
}

func newClockedEMRClient(t *testing.T, async bool) (*emr.Client, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		EMR: emrprovider.New(&config.Options{
			AccountID: testAccountID, Region: "us-east-1", Clock: clock, AsyncSettle: async,
		}),
		AccountID: testAccountID, Region: "us-east-1", Clock: clock,
	}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS("", "us-east-1", "test", "test", "")

	return emr.NewFromConfig(cfg, func(o *emr.Options) { o.BaseEndpoint = aws.String(ts.URL) }), clock
}

func wantCode(t *testing.T, what string, err error, code string) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != code {
		t.Errorf("%s: err = %v, want %s", what, err, code)
	}
}

func must[T any](t *testing.T, what string) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		return v
	}
}

func jarStep(name string) emrtypes.StepConfig {
	return emrtypes.StepConfig{
		Name: aws.String(name), HadoopJarStep: &emrtypes.HadoopJarStepConfig{Jar: aws.String("x.jar")},
	}
}

// A batch pipeline, and Terraform, wait for the cluster to run, read it again
// and later wait for it to end. Each first poll comes 30 seconds after the call
// before it, as in Terraform.
func TestSDKTransientClusterWaiters(t *testing.T) {
	const pollDelay = 30 * time.Second

	for name, async := range map[string]bool{"default": false, "async": true} {
		t.Run(name, func(t *testing.T) {
			c, clock := newClockedEMRClient(t, async)
			ctx := context.Background()

			run := must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
				Name: aws.String("etl"), Steps: []emrtypes.StepConfig{jarStep("a")},
				Instances: &emrtypes.JobFlowInstancesConfig{InstanceCount: aws.Int32(1), MasterInstanceType: aws.String("m5.xlarge")},
			}))
			in := &emr.DescribeClusterInput{ClusterId: run.JobFlowId}

			clock.Advance(pollDelay)

			if err := emr.NewClusterRunningWaiter(c).Wait(ctx, in, 5*time.Second); err != nil {
				t.Fatalf("running waiter: %v", err)
			}

			got := must[*emr.DescribeClusterOutput](t, "DescribeCluster")(c.DescribeCluster(ctx, in))
			if s := got.Cluster.Status.State; s != emrtypes.ClusterStateRunning {
				t.Errorf("state right after the waiter = %s, want RUNNING", s)
			}

			clock.Advance(pollDelay)

			if err := emr.NewClusterTerminatedWaiter(c).Wait(ctx, in, 5*time.Second); err != nil {
				t.Fatalf("terminated waiter: %v", err)
			}

			got = must[*emr.DescribeClusterOutput](t, "DescribeCluster")(c.DescribeCluster(ctx, in))
			if r := got.Cluster.Status.StateChangeReason; r.Code != emrtypes.ClusterStateChangeReasonCodeAllStepsCompleted {
				t.Errorf("reason = %+v", r)
			}
		})
	}
}

func TestSDKAsyncStepsAndCancel(t *testing.T) {
	c, clock := newAsyncEMRClient(t)
	ctx := context.Background()

	run := must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("etl"), ReleaseLabel: aws.String("emr-7.1.0"),
		Steps: []emrtypes.StepConfig{jarStep("a"), jarStep("b")},
		Instances: &emrtypes.JobFlowInstancesConfig{
			InstanceCount: aws.Int32(1), MasterInstanceType: aws.String("m5.xlarge"),
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
		},
	}))

	state := func() emrtypes.ClusterState {
		t.Helper()

		return must[*emr.DescribeClusterOutput](t, "DescribeCluster")(
			c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: run.JobFlowId})).Cluster.Status.State
	}

	if s := state(); s != emrtypes.ClusterStateStarting {
		t.Errorf("state = %s, want STARTING", s)
	}

	clock.Advance(2 * time.Second)

	if s := state(); s != emrtypes.ClusterStateRunning {
		t.Errorf("state = %s, want RUNNING", s)
	}

	running := must[*emr.ListStepsOutput](t, "ListSteps")(c.ListSteps(ctx, &emr.ListStepsInput{
		ClusterId: run.JobFlowId, StepStates: []emrtypes.StepState{emrtypes.StepStateRunning},
	})).Steps
	if len(running) != 1 || running[0].Status.Timeline.StartDateTime == nil || running[0].Status.Timeline.EndDateTime != nil {
		t.Fatalf("running steps: %+v", running)
	}

	_, err := c.CancelSteps(ctx, &emr.CancelStepsInput{
		ClusterId: run.JobFlowId, StepIds: []string{*running[0].Id}, StepCancellationOption: "KILL",
	})
	wantCode(t, "StepCancellationOption KILL", err, "ValidationException")

	cancel := must[*emr.CancelStepsOutput](t, "CancelSteps")(c.CancelSteps(ctx, &emr.CancelStepsInput{
		ClusterId: run.JobFlowId, StepIds: []string{*running[0].Id},
		StepCancellationOption: emrtypes.StepCancellationOptionTerminateProcess,
	}))
	if cancel.CancelStepsInfoList[0].Status != emrtypes.CancelStepsRequestStatusSubmitted {
		t.Errorf("cancel: %+v", cancel.CancelStepsInfoList)
	}

	clock.Advance(time.Second)

	st := must[*emr.DescribeStepOutput](t, "DescribeStep")(
		c.DescribeStep(ctx, &emr.DescribeStepInput{ClusterId: run.JobFlowId, StepId: running[0].Id}))
	if st.Step.Status.State != emrtypes.StepStateCancelled {
		t.Errorf("canceled step = %s", st.Step.Status.State)
	}

	clock.Advance(5 * time.Second)

	if s := state(); s != emrtypes.ClusterStateWaiting {
		t.Errorf("state = %s, want WAITING", s)
	}

	must[*emr.TerminateJobFlowsOutput](t, "Terminate")(
		c.TerminateJobFlows(ctx, &emr.TerminateJobFlowsInput{JobFlowIds: []string{*run.JobFlowId}}))

	if s := state(); s != emrtypes.ClusterStateTerminating {
		t.Errorf("state = %s, want TERMINATING", s)
	}
}

func TestSDKRunJobFlowChecksItsSteps(t *testing.T) {
	c := newEMRClient(t)

	for _, action := range []emrtypes.ActionOnFailure{"BOGUS", emrtypes.ActionOnFailureTerminateCluster} {
		st := jarStep("a")
		st.ActionOnFailure = action

		_, err := c.RunJobFlow(context.Background(), &emr.RunJobFlowInput{
			Name: aws.String("etl"), StepConcurrencyLevel: aws.Int32(5), Steps: []emrtypes.StepConfig{st},
			Instances: &emrtypes.JobFlowInstancesConfig{InstanceCount: aws.Int32(1), MasterInstanceType: aws.String("m5.xlarge")},
		})
		wantCode(t, "RunJobFlow with "+string(action), err, "ValidationException")
	}
}

func TestSDKModifyCluster(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()
	id := aws.String(runCluster(t, c))

	out := must[*emr.ModifyClusterOutput](t, "ModifyCluster")(
		c.ModifyCluster(ctx, &emr.ModifyClusterInput{ClusterId: id, StepConcurrencyLevel: aws.Int32(7)}))
	if aws.ToInt32(out.StepConcurrencyLevel) != 7 {
		t.Errorf("output: %v", out.StepConcurrencyLevel)
	}

	_, err := c.ModifyCluster(ctx, &emr.ModifyClusterInput{ClusterId: id, StepConcurrencyLevel: aws.Int32(300)})
	wantCode(t, "level 300", err, "ValidationException")

	_, err = c.ModifyCluster(ctx, &emr.ModifyClusterInput{ClusterId: aws.String("j-NOPE"), StepConcurrencyLevel: aws.Int32(2)})
	wantCode(t, "unknown cluster", err, "InvalidRequestException")
}

func TestSDKInstanceFleets(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	run := must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("fleets"), ReleaseLabel: aws.String("emr-7.1.0"),
		Instances: &emrtypes.JobFlowInstancesConfig{
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
			InstanceFleets: []emrtypes.InstanceFleetConfig{
				{
					InstanceFleetType: emrtypes.InstanceFleetTypeMaster, TargetOnDemandCapacity: aws.Int32(1),
					InstanceTypeConfigs: []emrtypes.InstanceTypeConfig{{InstanceType: aws.String("m5.xlarge")}},
				},
				{
					InstanceFleetType: emrtypes.InstanceFleetTypeCore, Name: aws.String("core"), TargetSpotCapacity: aws.Int32(4),
					InstanceTypeConfigs: []emrtypes.InstanceTypeConfig{{
						InstanceType: aws.String("m5.2xlarge"), WeightedCapacity: aws.Int32(2),
						EbsConfiguration: &emrtypes.EbsConfiguration{EbsBlockDeviceConfigs: []emrtypes.EbsBlockDeviceConfig{{
							VolumeSpecification: &emrtypes.VolumeSpecification{VolumeType: aws.String("gp3"), SizeInGB: aws.Int32(64)},
							VolumesPerInstance:  aws.Int32(2),
						}}},
					}},
					LaunchSpecifications: &emrtypes.InstanceFleetProvisioningSpecifications{
						SpotSpecification: &emrtypes.SpotProvisioningSpecification{
							TimeoutAction: emrtypes.SpotProvisioningTimeoutActionTerminateCluster, TimeoutDurationMinutes: aws.Int32(10),
						},
					},
				},
			},
		},
	}))

	desc := must[*emr.DescribeClusterOutput](t, "DescribeCluster")(
		c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: run.JobFlowId}))
	if desc.Cluster.InstanceCollectionType != emrtypes.InstanceCollectionTypeInstanceFleet {
		t.Errorf("collection = %s", desc.Cluster.InstanceCollectionType)
	}

	task := must[*emr.AddInstanceFleetOutput](t, "AddInstanceFleet")(c.AddInstanceFleet(ctx, &emr.AddInstanceFleetInput{
		ClusterId: run.JobFlowId,
		InstanceFleet: &emrtypes.InstanceFleetConfig{
			InstanceFleetType: emrtypes.InstanceFleetTypeTask, TargetOnDemandCapacity: aws.Int32(1),
			InstanceTypeConfigs: []emrtypes.InstanceTypeConfig{{InstanceType: aws.String("m5.xlarge")}},
		},
	}))

	must[*emr.ModifyInstanceFleetOutput](t, "ModifyInstanceFleet")(c.ModifyInstanceFleet(ctx, &emr.ModifyInstanceFleetInput{
		ClusterId: run.JobFlowId,
		InstanceFleet: &emrtypes.InstanceFleetModifyConfig{
			InstanceFleetId: task.InstanceFleetId, TargetOnDemandCapacity: aws.Int32(3),
		},
	}))

	fleets := must[*emr.ListInstanceFleetsOutput](t, "ListInstanceFleets")(
		c.ListInstanceFleets(ctx, &emr.ListInstanceFleetsInput{ClusterId: run.JobFlowId})).InstanceFleets
	if len(fleets) != 3 {
		t.Fatalf("%d fleets", len(fleets))
	}

	core := fleets[1]
	if spec := core.InstanceTypeSpecifications[0]; aws.ToInt32(core.ProvisionedSpotCapacity) != 4 ||
		aws.ToInt32(spec.WeightedCapacity) != 2 || len(spec.EbsBlockDevices) != 2 ||
		aws.ToString(spec.EbsBlockDevices[1].Device) != "/dev/sdc" ||
		aws.ToInt32(core.LaunchSpecifications.SpotSpecification.TimeoutDurationMinutes) != 10 {
		t.Errorf("core fleet: %+v", core)
	}

	if aws.ToInt32(fleets[2].ProvisionedOnDemandCapacity) != 3 {
		t.Errorf("task fleet: %+v", fleets[2])
	}

	insts := must[*emr.ListInstancesOutput](t, "ListInstances")(c.ListInstances(ctx, &emr.ListInstancesInput{
		ClusterId: run.JobFlowId, InstanceFleetId: task.InstanceFleetId,
	})).Instances
	if len(insts) != 3 || aws.ToString(insts[0].InstanceFleetId) != *task.InstanceFleetId || insts[0].InstanceGroupId != nil {
		t.Errorf("task instances: %+v", insts)
	}

	_, err := c.ListInstanceGroups(ctx, &emr.ListInstanceGroupsInput{ClusterId: run.JobFlowId})
	wantCode(t, "groups of a fleet cluster", err, "InvalidRequestException")
}

func TestSDKScalingPolicies(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()
	id := aws.String(runCluster(t, c))

	_, err := c.PutManagedScalingPolicy(ctx, &emr.PutManagedScalingPolicyInput{
		ClusterId: id, ManagedScalingPolicy: &emrtypes.ManagedScalingPolicy{ComputeLimits: &emrtypes.ComputeLimits{
			UnitType:             emrtypes.ComputeLimitsUnitTypeInstanceFleetUnits,
			MinimumCapacityUnits: aws.Int32(2), MaximumCapacityUnits: aws.Int32(9),
		}},
	})
	wantCode(t, "fleet units on instance groups", err, "ValidationException")

	empty := must[*emr.GetManagedScalingPolicyOutput](t, "GetManagedScalingPolicy")(
		c.GetManagedScalingPolicy(ctx, &emr.GetManagedScalingPolicyInput{ClusterId: id}))
	if empty.ManagedScalingPolicy != nil {
		t.Errorf("policy before put: %+v", empty.ManagedScalingPolicy)
	}

	must[*emr.PutManagedScalingPolicyOutput](t, "PutManagedScalingPolicy")(
		c.PutManagedScalingPolicy(ctx, &emr.PutManagedScalingPolicyInput{
			ClusterId: id, ManagedScalingPolicy: &emrtypes.ManagedScalingPolicy{ComputeLimits: &emrtypes.ComputeLimits{
				UnitType: emrtypes.ComputeLimitsUnitTypeInstances, MinimumCapacityUnits: aws.Int32(2), MaximumCapacityUnits: aws.Int32(9),
			}},
		}))

	got := must[*emr.GetManagedScalingPolicyOutput](t, "GetManagedScalingPolicy")(
		c.GetManagedScalingPolicy(ctx, &emr.GetManagedScalingPolicyInput{ClusterId: id}))
	if aws.ToInt32(got.ManagedScalingPolicy.ComputeLimits.MaximumCapacityUnits) != 9 {
		t.Errorf("policy: %+v", got.ManagedScalingPolicy)
	}

	must[*emr.RemoveManagedScalingPolicyOutput](t, "RemoveManagedScalingPolicy")(
		c.RemoveManagedScalingPolicy(ctx, &emr.RemoveManagedScalingPolicyInput{ClusterId: id}))

	groups := must[*emr.ListInstanceGroupsOutput](t, "ListInstanceGroups")(
		c.ListInstanceGroups(ctx, &emr.ListInstanceGroupsInput{ClusterId: id})).InstanceGroups

	policy := &emrtypes.AutoScalingPolicy{
		Constraints: &emrtypes.ScalingConstraints{MinCapacity: aws.Int32(1), MaxCapacity: aws.Int32(4)},
		Rules: []emrtypes.ScalingRule{{
			Name: aws.String("out"),
			Action: &emrtypes.ScalingAction{SimpleScalingPolicyConfiguration: &emrtypes.SimpleScalingPolicyConfiguration{
				ScalingAdjustment: aws.Int32(1),
			}},
			Trigger: &emrtypes.ScalingTrigger{CloudWatchAlarmDefinition: &emrtypes.CloudWatchAlarmDefinition{
				ComparisonOperator: emrtypes.ComparisonOperatorLessThan, MetricName: aws.String("YARNMemoryAvailablePercentage"),
				Period: aws.Int32(300), Threshold: aws.Float64(15),
			}},
		}},
	}

	put := must[*emr.PutAutoScalingPolicyOutput](t, "PutAutoScalingPolicy")(c.PutAutoScalingPolicy(ctx, &emr.PutAutoScalingPolicyInput{
		ClusterId: id, InstanceGroupId: groups[1].Id, AutoScalingPolicy: policy,
	}))
	if put.AutoScalingPolicy.Status.State != emrtypes.AutoScalingPolicyStateAttached || put.ClusterArn == nil {
		t.Errorf("put: %+v", put)
	}

	groups = must[*emr.ListInstanceGroupsOutput](t, "ListInstanceGroups")(
		c.ListInstanceGroups(ctx, &emr.ListInstanceGroupsInput{ClusterId: id})).InstanceGroups
	if p := groups[1].AutoScalingPolicy; p == nil || aws.ToInt32(p.Constraints.MaxCapacity) != 4 ||
		aws.ToString(p.Rules[0].Trigger.CloudWatchAlarmDefinition.Dimensions[0].Value) != *id {
		t.Errorf("listed policy: %+v", p)
	}

	_, err = c.PutAutoScalingPolicy(ctx, &emr.PutAutoScalingPolicyInput{
		ClusterId: id, InstanceGroupId: groups[0].Id, AutoScalingPolicy: policy,
	})
	wantCode(t, "MASTER group", err, "ValidationException")

	must[*emr.RemoveAutoScalingPolicyOutput](t, "RemoveAutoScalingPolicy")(
		c.RemoveAutoScalingPolicy(ctx, &emr.RemoveAutoScalingPolicyInput{ClusterId: id, InstanceGroupId: groups[1].Id}))
}

func TestSDKAdvancedRunJobFlowFields(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	run := must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("adv"), ReleaseLabel: aws.String("emr-7.1.0"),
		CustomAmiId: aws.String("ami-1"), EbsRootVolumeSize: aws.Int32(40), EbsRootVolumeIops: aws.Int32(3000),
		EbsRootVolumeThroughput: aws.Int32(125), ScaleDownBehavior: emrtypes.ScaleDownBehaviorTerminateAtTaskCompletion,
		RepoUpgradeOnBoot: emrtypes.RepoUpgradeOnBootNone, OSReleaseLabel: aws.String("2023.4"),
		AutoScalingRole: aws.String("EMR_AS"), LogEncryptionKmsKeyId: aws.String("arn:aws:kms:k"),
		Configurations: []emrtypes.Configuration{{
			Classification: aws.String("hadoop-env"),
			Configurations: []emrtypes.Configuration{{
				Classification: aws.String("export"), Properties: map[string]string{"JAVA_HOME": "/j"},
			}},
		}},
		KerberosAttributes: &emrtypes.KerberosAttributes{Realm: aws.String("R"), KdcAdminPassword: aws.String("secret")},
		PlacementGroupConfigs: []emrtypes.PlacementGroupConfig{{
			InstanceRole: emrtypes.InstanceRoleTypeMaster, PlacementStrategy: emrtypes.PlacementGroupStrategySpread,
		}},
		Instances: &emrtypes.JobFlowInstancesConfig{
			InstanceGroups: []emrtypes.InstanceGroupConfig{{
				InstanceRole: emrtypes.InstanceRoleTypeMaster, InstanceType: aws.String("m5.xlarge"), InstanceCount: aws.Int32(1),
				CustomAmiId:    aws.String("ami-2"),
				Configurations: []emrtypes.Configuration{{Classification: aws.String("yarn-site")}},
			}},
			Ec2SubnetIds:                   []string{"subnet-1", "subnet-2"},
			Placement:                      &emrtypes.PlacementType{AvailabilityZone: aws.String("us-east-1a")},
			EmrManagedMasterSecurityGroup:  aws.String("sg-m"),
			AdditionalMasterSecurityGroups: []string{"sg-x"},
			UnhealthyNodeReplacement:       aws.Bool(true),
		},
	}))

	cl := must[*emr.DescribeClusterOutput](t, "DescribeCluster")(
		c.DescribeCluster(ctx, &emr.DescribeClusterInput{ClusterId: run.JobFlowId})).Cluster

	for name, pair := range map[string][2]any{
		"CustomAmiId":              {aws.ToString(cl.CustomAmiId), "ami-1"},
		"EbsRootVolumeSize":        {aws.ToInt32(cl.EbsRootVolumeSize), int32(40)},
		"EbsRootVolumeIops":        {aws.ToInt32(cl.EbsRootVolumeIops), int32(3000)},
		"EbsRootVolumeThroughput":  {aws.ToInt32(cl.EbsRootVolumeThroughput), int32(125)},
		"ScaleDownBehavior":        {cl.ScaleDownBehavior, emrtypes.ScaleDownBehaviorTerminateAtTaskCompletion},
		"RepoUpgradeOnBoot":        {cl.RepoUpgradeOnBoot, emrtypes.RepoUpgradeOnBootNone},
		"OSReleaseLabel":           {aws.ToString(cl.OSReleaseLabel), "2023.4"},
		"AutoScalingRole":          {aws.ToString(cl.AutoScalingRole), "EMR_AS"},
		"LogEncryptionKmsKeyId":    {aws.ToString(cl.LogEncryptionKmsKeyId), "arn:aws:kms:k"},
		"Ec2SubnetId":              {aws.ToString(cl.Ec2InstanceAttributes.Ec2SubnetId), "subnet-1"},
		"RequestedEc2SubnetIds":    {len(cl.Ec2InstanceAttributes.RequestedEc2SubnetIds), 2},
		"Ec2AvailabilityZone":      {aws.ToString(cl.Ec2InstanceAttributes.Ec2AvailabilityZone), "us-east-1a"},
		"master security group":    {aws.ToString(cl.Ec2InstanceAttributes.EmrManagedMasterSecurityGroup), "sg-m"},
		"additional groups":        {len(cl.Ec2InstanceAttributes.AdditionalMasterSecurityGroups), 1},
		"PlacementGroups":          {len(cl.PlacementGroups), 1},
		"UnhealthyNodeReplacement": {aws.ToBool(cl.UnhealthyNodeReplacement), true},
		"Kerberos realm":           {aws.ToString(cl.KerberosAttributes.Realm), "R"},
		"Kerberos password":        {cl.KerberosAttributes.KdcAdminPassword == nil, true},
		"nested configuration":     {cl.Configurations[0].Configurations[0].Properties["JAVA_HOME"], "/j"},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %v, want %v", name, pair[0], pair[1])
		}
	}

	g := must[*emr.ListInstanceGroupsOutput](t, "ListInstanceGroups")(
		c.ListInstanceGroups(ctx, &emr.ListInstanceGroupsInput{ClusterId: run.JobFlowId})).InstanceGroups[0]
	if aws.ToString(g.CustomAmiId) != "ami-2" || len(g.Configurations) != 1 {
		t.Errorf("group: %+v", g)
	}

	_, err := c.RunJobFlow(ctx, &emr.RunJobFlowInput{
		Name: aws.String("bad"), ScaleDownBehavior: "NEVER", Instances: &emrtypes.JobFlowInstancesConfig{},
	})
	wantCode(t, "bad ScaleDownBehavior", err, "ValidationException")
}

func TestSDKListPagination(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	for i := range 120 {
		must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
			Name: aws.String(fmt.Sprint(i)), Instances: &emrtypes.JobFlowInstancesConfig{},
		}))
	}

	seen := map[string]bool{}
	pages := 0

	for p := emr.NewListClustersPaginator(c, &emr.ListClustersInput{}); p.HasMorePages(); pages++ {
		out := must[*emr.ListClustersOutput](t, "ListClusters")(p.NextPage(ctx))
		for _, cl := range out.Clusters {
			seen[*cl.Id] = true
		}

		// A cluster created meanwhile must not shift the pages.
		must[*emr.RunJobFlowOutput](t, "RunJobFlow")(c.RunJobFlow(ctx, &emr.RunJobFlowInput{
			Name: aws.String("late"), Instances: &emrtypes.JobFlowInstancesConfig{},
		}))
	}

	if len(seen) != 120 || pages != 3 {
		t.Errorf("%d clusters in %d pages, want 120 in 3", len(seen), pages)
	}

	// The cluster the marker names leaves the filtered list between two calls.
	active := &emr.ListClustersInput{ClusterStates: []emrtypes.ClusterState{emrtypes.ClusterStateWaiting}}
	first := must[*emr.ListClustersOutput](t, "ListClusters")(c.ListClusters(ctx, active))
	last := first.Clusters[len(first.Clusters)-1].Id

	must[*emr.TerminateJobFlowsOutput](t, "Terminate")(
		c.TerminateJobFlows(ctx, &emr.TerminateJobFlowsInput{JobFlowIds: []string{*last}}))

	active.Marker = first.Marker

	second := must[*emr.ListClustersOutput](t, "ListClusters")(c.ListClusters(ctx, active))
	if len(second.Clusters) != 50 || *second.Clusters[0].Id >= *last {
		t.Errorf("second page: %d entries", len(second.Clusters))
	}

	for _, bad := range []string{"!!", "zz"} {
		_, err := c.ListClusters(ctx, &emr.ListClustersInput{Marker: &bad})
		wantCode(t, "marker "+bad, err, "InvalidRequestException")
	}

	id := runCluster(t, c)

	add := &emr.AddJobFlowStepsInput{JobFlowId: &id}
	for range 60 {
		add.Steps = append(add.Steps, jarStep("s"))
	}

	must[*emr.AddJobFlowStepsOutput](t, "AddJobFlowSteps")(c.AddJobFlowSteps(ctx, add))

	page := must[*emr.ListStepsOutput](t, "ListSteps")(c.ListSteps(ctx, &emr.ListStepsInput{ClusterId: &id}))
	if len(page.Steps) != 50 || page.Marker == nil {
		t.Errorf("ListSteps page: %d, marker %v", len(page.Steps), page.Marker)
	}

	stepIDs := make([]string, 11)
	for i := range stepIDs {
		stepIDs[i] = *page.Steps[i].Id
	}

	_, err := c.ListSteps(ctx, &emr.ListStepsInput{ClusterId: &id, StepIds: stepIDs})
	wantCode(t, "11 step ids", err, "ValidationException")
}

func TestSDKReleaseAndInstanceTypeCatalogs(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	first := must[*emr.ListReleaseLabelsOutput](t, "ListReleaseLabels")(
		c.ListReleaseLabels(ctx, &emr.ListReleaseLabelsInput{MaxResults: aws.Int32(5)}))
	next := must[*emr.ListReleaseLabelsOutput](t, "ListReleaseLabels")(
		c.ListReleaseLabels(ctx, &emr.ListReleaseLabelsInput{MaxResults: aws.Int32(5), NextToken: first.NextToken}))

	if len(first.ReleaseLabels) != 5 || len(next.ReleaseLabels) != 5 || first.ReleaseLabels[4] == next.ReleaseLabels[0] {
		t.Errorf("pages: %v %v", first.ReleaseLabels, next.ReleaseLabels)
	}

	_, err := c.ListReleaseLabels(ctx, &emr.ListReleaseLabelsInput{MaxResults: aws.Int32(101)})
	wantCode(t, "MaxResults 101", err, "ValidationException")

	in := &emr.ListSupportedInstanceTypesInput{ReleaseLabel: aws.String("emr-7.1.0")}
	seen := map[string]bool{}

	for {
		out := must[*emr.ListSupportedInstanceTypesOutput](t, "ListSupportedInstanceTypes")(c.ListSupportedInstanceTypes(ctx, in))
		for _, x := range out.SupportedInstanceTypes {
			seen[*x.Type] = true
		}

		if in.Marker = out.Marker; in.Marker == nil {
			break
		}
	}

	if len(seen) < 300 || !seen["m5.xlarge"] {
		t.Errorf("%d instance types", len(seen))
	}
}

func TestSDKBlockPublicAccess(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	must[*emr.PutBlockPublicAccessConfigurationOutput](t, "Put")(
		c.PutBlockPublicAccessConfiguration(ctx, &emr.PutBlockPublicAccessConfigurationInput{
			BlockPublicAccessConfiguration: &emrtypes.BlockPublicAccessConfiguration{
				BlockPublicSecurityGroupRules:          aws.Bool(true),
				PermittedPublicSecurityGroupRuleRanges: []emrtypes.PortRange{{MinRange: aws.Int32(80), MaxRange: aws.Int32(81)}},
			},
		}))

	got := must[*emr.GetBlockPublicAccessConfigurationOutput](t, "Get")(
		c.GetBlockPublicAccessConfiguration(ctx, &emr.GetBlockPublicAccessConfigurationInput{}))
	if r := got.BlockPublicAccessConfiguration.PermittedPublicSecurityGroupRuleRanges; len(r) != 1 || aws.ToInt32(r[0].MaxRange) != 81 {
		t.Errorf("ranges: %+v", r)
	}

	if m := got.BlockPublicAccessConfigurationMetadata; m.CreationDateTime == nil || m.CreatedByArn == nil {
		t.Errorf("metadata: %+v", m)
	}
}

func TestSDKStudiosAndNotebooks(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()

	s := must[*emr.CreateStudioOutput](t, "CreateStudio")(c.CreateStudio(ctx, &emr.CreateStudioInput{
		Name: aws.String("s"), AuthMode: emrtypes.AuthModeSso, VpcId: aws.String("vpc-1"), SubnetIds: []string{"subnet-1"},
		ServiceRole: aws.String("r"), UserRole: aws.String("u"), WorkspaceSecurityGroupId: aws.String("sg-1"),
		EngineSecurityGroupId: aws.String("sg-2"), DefaultS3Location: aws.String("s3://b"),
		Tags: []emrtypes.Tag{{Key: aws.String("k"), Value: aws.String("v")}},
	}))

	must[*emr.UpdateStudioOutput](t, "UpdateStudio")(
		c.UpdateStudio(ctx, &emr.UpdateStudioInput{StudioId: s.StudioId, Description: aws.String("d")}))

	d := must[*emr.DescribeStudioOutput](t, "DescribeStudio")(
		c.DescribeStudio(ctx, &emr.DescribeStudioInput{StudioId: s.StudioId})).Studio
	if aws.ToString(d.Description) != "d" || d.StudioArn == nil || d.CreationTime == nil || len(d.Tags) != 1 || len(d.SubnetIds) != 1 {
		t.Errorf("studio: %+v", d)
	}

	must[*emr.CreateStudioSessionMappingOutput](t, "CreateStudioSessionMapping")(
		c.CreateStudioSessionMapping(ctx, &emr.CreateStudioSessionMappingInput{
			StudioId: s.StudioId, IdentityType: emrtypes.IdentityTypeUser, IdentityId: aws.String("u-1"),
			SessionPolicyArn: aws.String("arn:aws:iam::1:policy/p"),
		}))

	sm := must[*emr.GetStudioSessionMappingOutput](t, "GetStudioSessionMapping")(
		c.GetStudioSessionMapping(ctx, &emr.GetStudioSessionMappingInput{
			StudioId: s.StudioId, IdentityType: emrtypes.IdentityTypeUser, IdentityId: aws.String("u-1"),
		})).SessionMapping
	if aws.ToString(sm.SessionPolicyArn) != "arn:aws:iam::1:policy/p" || sm.LastModifiedTime == nil {
		t.Errorf("mapping: %+v", sm)
	}

	if l := must[*emr.ListStudioSessionMappingsOutput](t, "ListStudioSessionMappings")(
		c.ListStudioSessionMappings(ctx, &emr.ListStudioSessionMappingsInput{StudioId: s.StudioId})); len(l.SessionMappings) != 1 {
		t.Errorf("mappings: %+v", l.SessionMappings)
	}

	id := runCluster(t, c)
	n := must[*emr.StartNotebookExecutionOutput](t, "StartNotebookExecution")(
		c.StartNotebookExecution(ctx, &emr.StartNotebookExecutionInput{
			ExecutionEngine: &emrtypes.ExecutionEngineConfig{Id: &id}, ServiceRole: aws.String("r"),
			EditorId: aws.String("e-1"), RelativePath: aws.String("n.ipynb"), EnvironmentVariables: map[string]string{"A": "b"},
		}))

	ne := must[*emr.DescribeNotebookExecutionOutput](t, "DescribeNotebookExecution")(
		c.DescribeNotebookExecution(ctx, &emr.DescribeNotebookExecutionInput{NotebookExecutionId: n.NotebookExecutionId})).NotebookExecution
	if ne.Status != emrtypes.NotebookExecutionStatusFinished || ne.EndTime == nil || ne.EnvironmentVariables["A"] != "b" {
		t.Errorf("execution: %+v", ne)
	}

	if l := must[*emr.ListNotebookExecutionsOutput](t, "ListNotebookExecutions")(
		c.ListNotebookExecutions(ctx, &emr.ListNotebookExecutionsInput{ExecutionEngineId: &id})); len(l.NotebookExecutions) != 1 {
		t.Errorf("executions: %+v", l.NotebookExecutions)
	}

	_, err := c.StopNotebookExecution(ctx, &emr.StopNotebookExecutionInput{NotebookExecutionId: n.NotebookExecutionId})
	wantCode(t, "stop finished", err, "InvalidRequestException")

	must[*emr.DeleteStudioOutput](t, "DeleteStudio")(c.DeleteStudio(ctx, &emr.DeleteStudioInput{StudioId: s.StudioId}))

	_, err = c.DescribeStudio(ctx, &emr.DescribeStudioInput{StudioId: s.StudioId})
	wantCode(t, "deleted studio", err, "InvalidRequestException")
}
