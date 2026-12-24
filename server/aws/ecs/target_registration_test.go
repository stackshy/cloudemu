package ecs_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/stackshy/cloudemu/v2"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	provecs "github.com/stackshy/cloudemu/v2/providers/aws/ecs"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// launchEC2 starts a running EC2 instance and returns its id. ELBv2 only
// accepts real, running instances as targets.
func launchEC2(t *testing.T, cloud *awsprovider.Provider) string {
	t.Helper()

	insts, err := cloud.EC2.RunInstances(context.Background(),
		computedriver.InstanceConfig{ImageID: "ami-12345", InstanceType: "t2.micro"}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	return insts[0].ID
}

// newECSAndELBServer wires both the ECS and ELBv2 wire handlers to the same
// cloud provider on one httptest server, so the cross-service target
// registration wired in providers/aws.New (ECS.SetTargetRegistrar(ELB)) is
// exercised end-to-end, exactly as it is in a real `cloudemu serve` process.
func newECSAndELBServer(t *testing.T) (*awsecs.Client, *elb.Client, *awsprovider.Provider) {
	t.Helper()

	cloud := cloudemu.NewAWS()
	srv := awsserver.New(awsserver.Drivers{ECS: cloud.ECS, ELB: cloud.ELB})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	ecsClient := awsecs.NewFromConfig(cfg, func(o *awsecs.Options) { o.BaseEndpoint = aws.String(ts.URL) })
	elbClient := elb.NewFromConfig(cfg, func(o *elb.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	return ecsClient, elbClient, cloud
}

// TestSDKServiceRegistersTargetsWithELBv2 drives a real bridge-mode ECS
// service through the live wire server end-to-end: CreateTargetGroup ->
// CreateService(desiredCount=2, loadBalancers=[...]) must register both
// RUNNING tasks with the target group (DescribeTargetHealth shows 2 targets),
// DescribeTasks must report the dynamically assigned host port as a
// networkBinding, and scaling the service to 0 must deregister the targets.
func TestSDKServiceRegistersTargetsWithELBv2(t *testing.T) {
	ecsClient, elbClient, cloud := newECSAndELBServer(t)
	ctx := context.Background()

	if _, err := ecsClient.CreateCluster(ctx, &awsecs.CreateClusterInput{ClusterName: aws.String("prod")}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	// Bridge mode (the EC2 default) with a dynamic host port (hostPort unset),
	// so registration must resolve the ECS-assigned port, not a caller-supplied one.
	if _, err := ecsClient.RegisterTaskDefinition(ctx, &awsecs.RegisterTaskDefinitionInput{
		Family: aws.String("web"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name:      aws.String("nginx"),
			Image:     aws.String("nginx:latest"),
			Cpu:       128,
			Memory:    aws.Int32(256),
			Essential: aws.Bool(true),
			PortMappings: []ecstypes.PortMapping{{
				ContainerPort: aws.Int32(80),
			}},
		}},
	}); err != nil {
		t.Fatalf("RegisterTaskDefinition: %v", err)
	}

	// Seed two instances, each with capacity for exactly one task, so the
	// service's first-fit placement spreads the two tasks across both instances
	// (rather than stacking them on one) and registration must be keyed per task.
	web1 := launchEC2(t, cloud)
	web2 := launchEC2(t, cloud)
	cloud.ECS.SeedContainerInstance("prod", web1, provecs.WithCapacity(128, 256))
	cloud.ECS.SeedContainerInstance("prod", web2, provecs.WithCapacity(128, 256))

	tg, err := elbClient.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name:       aws.String("web-tg"),
		Protocol:   elbtypes.ProtocolEnumHttp,
		Port:       aws.Int32(80),
		VpcId:      aws.String("vpc-123"),
		TargetType: elbtypes.TargetTypeEnumInstance,
	})
	if err != nil {
		t.Fatalf("CreateTargetGroup: %v", err)
	}

	tgARN := aws.ToString(tg.TargetGroups[0].TargetGroupArn)

	svc, err := ecsClient.CreateService(ctx, &awsecs.CreateServiceInput{
		Cluster:        aws.String("prod"),
		ServiceName:    aws.String("web-svc"),
		TaskDefinition: aws.String("web"),
		DesiredCount:   aws.Int32(2),
		LoadBalancers: []ecstypes.LoadBalancer{{
			TargetGroupArn: aws.String(tgARN),
			ContainerName:  aws.String("nginx"),
			ContainerPort:  aws.Int32(80),
		}},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if svc.Service.RunningCount != 2 {
		t.Fatalf("CreateService runningCount = %d, want 2", svc.Service.RunningCount)
	}

	// The HIGH-severity regression: DescribeTargetHealth must show both
	// converged tasks registered, not the empty set the bug reported.
	health, err := elbClient.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(tgARN)})
	if err != nil {
		t.Fatalf("DescribeTargetHealth: %v", err)
	}

	if len(health.TargetHealthDescriptions) != 2 {
		t.Fatalf("DescribeTargetHealth registered = %d, want 2: %+v", len(health.TargetHealthDescriptions), health.TargetHealthDescriptions)
	}

	registeredIDs := map[string]bool{}

	for _, th := range health.TargetHealthDescriptions {
		id := aws.ToString(th.Target.Id)
		registeredIDs[id] = true

		if id != web1 && id != web2 {
			t.Fatalf("registered target id = %q, want %s or %s", id, web1, web2)
		}

		port := aws.ToInt32(th.Target.Port)
		if port < 32768 || port > 65535 {
			t.Fatalf("registered target port = %d, want a dynamic ephemeral port", port)
		}
	}

	if len(registeredIDs) != 2 {
		t.Fatalf("registered target ids = %v, want both container instances distinctly registered", registeredIDs)
	}

	// The MEDIUM-severity regression: DescribeTasks must report the same
	// dynamically assigned host port as a networkBinding.
	listTasks, err := ecsClient.ListTasks(ctx, &awsecs.ListTasksInput{
		Cluster: aws.String("prod"), ServiceName: aws.String("web-svc"),
	})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}

	if len(listTasks.TaskArns) != 2 {
		t.Fatalf("ListTasks = %d arns, want 2", len(listTasks.TaskArns))
	}

	descTasks, err := ecsClient.DescribeTasks(ctx, &awsecs.DescribeTasksInput{
		Cluster: aws.String("prod"), Tasks: listTasks.TaskArns,
	})
	if err != nil {
		t.Fatalf("DescribeTasks: %v", err)
	}

	for _, task := range descTasks.Tasks {
		if len(task.Containers) != 1 {
			t.Fatalf("task containers = %d, want 1: %+v", len(task.Containers), task.Containers)
		}

		bindings := task.Containers[0].NetworkBindings
		if len(bindings) != 1 {
			t.Fatalf("task networkBindings = %d, want 1: %+v", len(bindings), bindings)
		}

		nb := bindings[0]
		if aws.ToInt32(nb.ContainerPort) != 80 {
			t.Fatalf("networkBinding containerPort = %d, want 80", aws.ToInt32(nb.ContainerPort))
		}

		if aws.ToInt32(nb.HostPort) < 32768 || aws.ToInt32(nb.HostPort) > 65535 {
			t.Fatalf("networkBinding hostPort = %d, want a dynamic ephemeral port", aws.ToInt32(nb.HostPort))
		}

		if aws.ToString(nb.BindIP) != "0.0.0.0" {
			t.Fatalf("networkBinding bindIP = %q, want 0.0.0.0", aws.ToString(nb.BindIP))
		}

		if nb.Protocol != ecstypes.TransportProtocolTcp {
			t.Fatalf("networkBinding protocol = %q, want tcp", nb.Protocol)
		}
	}

	// Scaling the service to 0 must drain its tasks and deregister them.
	if _, err := ecsClient.UpdateService(ctx, &awsecs.UpdateServiceInput{
		Cluster: aws.String("prod"), Service: aws.String("web-svc"), DesiredCount: aws.Int32(0),
	}); err != nil {
		t.Fatalf("UpdateService scale to 0: %v", err)
	}

	healthAfter, err := elbClient.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(tgARN)})
	if err != nil {
		t.Fatalf("DescribeTargetHealth after scale to 0: %v", err)
	}

	if len(healthAfter.TargetHealthDescriptions) != 0 {
		t.Fatalf("DescribeTargetHealth after scale to 0 = %d, want 0: %+v",
			len(healthAfter.TargetHealthDescriptions), healthAfter.TargetHealthDescriptions)
	}
}

// TestSDKServiceRegistersBothTasksOnSameInstance is the regression case for
// the target-health store overwriting a second registration: when two of a
// service's bridge-mode tasks land on the SAME container instance, ELBv2
// registers that one instance ID twice with two different dynamic host
// ports (exactly the "port override" pattern documented in the RegisterTargets
// API reference's "Register targets by instance ID using port overrides"
// example, which registers i-80c8dd94 as Port=80 and Port=766 in the same
// call). DescribeTargetHealth must report both entries, keyed by (id, port),
// not have the second registration overwrite the first because they share an
// instance ID.
func TestSDKServiceRegistersBothTasksOnSameInstance(t *testing.T) {
	ecsClient, elbClient, cloud := newECSAndELBServer(t)
	ctx := context.Background()

	if _, err := ecsClient.CreateCluster(ctx, &awsecs.CreateClusterInput{ClusterName: aws.String("prod")}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := ecsClient.RegisterTaskDefinition(ctx, &awsecs.RegisterTaskDefinitionInput{
		Family: aws.String("web"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name:      aws.String("nginx"),
			Image:     aws.String("nginx:latest"),
			Cpu:       128,
			Memory:    aws.Int32(256),
			Essential: aws.Bool(true),
			PortMappings: []ecstypes.PortMapping{{
				ContainerPort: aws.Int32(80),
			}},
		}},
	}); err != nil {
		t.Fatalf("RegisterTaskDefinition: %v", err)
	}

	// A single instance sized for exactly two tasks, so both of the
	// service's desired tasks are placed on it and register against ELBv2
	// under the same instance ID with two distinct dynamic host ports.
	web1 := launchEC2(t, cloud)
	cloud.ECS.SeedContainerInstance("prod", web1, provecs.WithCapacity(256, 512))

	tg, err := elbClient.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name:       aws.String("web-tg"),
		Protocol:   elbtypes.ProtocolEnumHttp,
		Port:       aws.Int32(80),
		VpcId:      aws.String("vpc-123"),
		TargetType: elbtypes.TargetTypeEnumInstance,
	})
	if err != nil {
		t.Fatalf("CreateTargetGroup: %v", err)
	}

	tgARN := aws.ToString(tg.TargetGroups[0].TargetGroupArn)

	svc, err := ecsClient.CreateService(ctx, &awsecs.CreateServiceInput{
		Cluster:        aws.String("prod"),
		ServiceName:    aws.String("web-svc"),
		TaskDefinition: aws.String("web"),
		DesiredCount:   aws.Int32(2),
		LoadBalancers: []ecstypes.LoadBalancer{{
			TargetGroupArn: aws.String(tgARN),
			ContainerName:  aws.String("nginx"),
			ContainerPort:  aws.Int32(80),
		}},
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	if svc.Service.RunningCount != 2 {
		t.Fatalf("CreateService runningCount = %d, want 2", svc.Service.RunningCount)
	}

	health, err := elbClient.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(tgARN)})
	if err != nil {
		t.Fatalf("DescribeTargetHealth: %v", err)
	}

	// The regression: without the (id, port) composite key, the second
	// RegisterTargets for the instance overwrites the first and only one target
	// survives.
	if len(health.TargetHealthDescriptions) != 2 {
		t.Fatalf("DescribeTargetHealth registered = %d, want 2 (same instance, two ports): %+v",
			len(health.TargetHealthDescriptions), health.TargetHealthDescriptions)
	}

	ports := map[int32]bool{}

	for _, th := range health.TargetHealthDescriptions {
		id := aws.ToString(th.Target.Id)
		if id != web1 {
			t.Fatalf("registered target id = %q, want %s (both tasks on the same instance)", id, web1)
		}

		port := aws.ToInt32(th.Target.Port)
		if port < 32768 || port > 65535 {
			t.Fatalf("registered target port = %d, want a dynamic ephemeral port", port)
		}

		ports[port] = true
	}

	if len(ports) != 2 {
		t.Fatalf("registered target ports = %v, want two distinct host ports on the shared instance", ports)
	}

	// Scaling to 0 must deregister both (id, port) entries, not leave one
	// behind because deregistration also collapsed on instance ID alone.
	if _, err := ecsClient.UpdateService(ctx, &awsecs.UpdateServiceInput{
		Cluster: aws.String("prod"), Service: aws.String("web-svc"), DesiredCount: aws.Int32(0),
	}); err != nil {
		t.Fatalf("UpdateService scale to 0: %v", err)
	}

	healthAfter, err := elbClient.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(tgARN)})
	if err != nil {
		t.Fatalf("DescribeTargetHealth after scale to 0: %v", err)
	}

	if len(healthAfter.TargetHealthDescriptions) != 0 {
		t.Fatalf("DescribeTargetHealth after scale to 0 = %d, want 0: %+v",
			len(healthAfter.TargetHealthDescriptions), healthAfter.TargetHealthDescriptions)
	}
}

// TestSDKServiceFakeInstanceIDIsNotRegistered pins that a container instance
// whose EC2 instance does not exist never lands in the target group: ELBv2
// rejects the unknown id with InvalidTarget and the scheduler drops the error.
func TestSDKServiceFakeInstanceIDIsNotRegistered(t *testing.T) {
	ecsClient, elbClient, cloud := newECSAndELBServer(t)
	ctx := context.Background()

	if _, err := ecsClient.CreateCluster(ctx, &awsecs.CreateClusterInput{ClusterName: aws.String("prod")}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := ecsClient.RegisterTaskDefinition(ctx, &awsecs.RegisterTaskDefinitionInput{
		Family: aws.String("web"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			Name: aws.String("nginx"), Image: aws.String("nginx:latest"), Cpu: 128, Memory: aws.Int32(256),
			Essential:    aws.Bool(true),
			PortMappings: []ecstypes.PortMapping{{ContainerPort: aws.Int32(80)}},
		}},
	}); err != nil {
		t.Fatalf("RegisterTaskDefinition: %v", err)
	}

	cloud.ECS.SeedContainerInstance("prod", "i-doesnotexist", provecs.WithCapacity(128, 256))

	tg, err := elbClient.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name: aws.String("web-tg"), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80),
		VpcId: aws.String("vpc-123"), TargetType: elbtypes.TargetTypeEnumInstance,
	})
	if err != nil {
		t.Fatalf("CreateTargetGroup: %v", err)
	}

	tgARN := aws.ToString(tg.TargetGroups[0].TargetGroupArn)

	if _, err := ecsClient.CreateService(ctx, &awsecs.CreateServiceInput{
		Cluster: aws.String("prod"), ServiceName: aws.String("web-svc"), TaskDefinition: aws.String("web"),
		DesiredCount: aws.Int32(1),
		LoadBalancers: []ecstypes.LoadBalancer{{
			TargetGroupArn: aws.String(tgARN), ContainerName: aws.String("nginx"), ContainerPort: aws.Int32(80),
		}},
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	health, err := elbClient.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(tgARN)})
	if err != nil {
		t.Fatalf("DescribeTargetHealth: %v", err)
	}

	if n := len(health.TargetHealthDescriptions); n != 0 {
		t.Fatalf("registered targets = %d, want 0 for a nonexistent instance", n)
	}
}
