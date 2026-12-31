package redshift_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsredshift "github.com/aws/aws-sdk-go-v2/service/redshift"
	rstypes "github.com/aws/aws-sdk-go-v2/service/redshift/types"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const schedulerRole = "arn:aws:iam::123456789012:role/scheduler"

// fullServer runs every AWS service behind one endpoint, with a fake clock.
func fullServer(t *testing.T) (*awsprovider.Provider, *config.FakeClock, aws.Config) {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAWS(config.WithClock(fc))
	ts := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	return cloud, fc, sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
}

func mustCluster(t *testing.T, client *awsredshift.Client, id string) {
	t.Helper()

	_, err := client.CreateCluster(context.Background(), &awsredshift.CreateClusterInput{
		ClusterIdentifier: aws.String(id), NodeType: aws.String("ra3.xlplus"), NumberOfNodes: aws.Int32(2),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("Passw0rd1"),
	})
	noErr(t, err)
}

func noErr(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// wantFault checks the error code and HTTP status the client saw.
func wantFault(t *testing.T, err error, code string, status int) {
	t.Helper()

	var (
		api  smithy.APIError
		resp *smithyhttp.ResponseError
	)

	if !errors.As(err, &api) || api.ErrorCode() != code || !errors.As(err, &resp) || resp.HTTPStatusCode() != status {
		t.Fatalf("err = %v, want %s with status %d", err, code, status)
	}
}

func TestSDKRedshiftLogging(t *testing.T) {
	_, _, cfg := fullServer(t)
	ctx := context.Background()
	client := awsredshift.NewFromConfig(cfg)
	s3c := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })
	id := aws.String("c1")

	mustCluster(t, client, "c1")

	_, err := client.EnableLogging(ctx, &awsredshift.EnableLoggingInput{ClusterIdentifier: id, BucketName: aws.String("audit-logs")})
	wantFault(t, err, "BucketNotFoundFault", http.StatusBadRequest)

	var typed *rstypes.BucketNotFoundFault
	if !errors.As(err, &typed) {
		t.Fatalf("err = %T, want the typed BucketNotFoundFault", err)
	}

	_, err = s3c.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("audit-logs")})
	noErr(t, err)

	_, err = client.EnableLogging(ctx, &awsredshift.EnableLoggingInput{
		ClusterIdentifier: id, BucketName: aws.String("audit-logs"), S3KeyPrefix: aws.String("rs/"),
	})
	noErr(t, err)

	got, err := client.DescribeLoggingStatus(ctx, &awsredshift.DescribeLoggingStatusInput{ClusterIdentifier: id})
	noErr(t, err)

	if !aws.ToBool(got.LoggingEnabled) || aws.ToString(got.BucketName) != "audit-logs" || aws.ToString(got.S3KeyPrefix) != "rs/" {
		t.Fatalf("logging status = %+v", got)
	}

	cw, err := client.EnableLogging(ctx, &awsredshift.EnableLoggingInput{
		ClusterIdentifier: id, LogDestinationType: rstypes.LogDestinationTypeCloudwatch, LogExports: []string{"connectionlog", "userlog"},
	})
	noErr(t, err)

	if len(cw.LogExports) != 2 || cw.LogDestinationType != rstypes.LogDestinationTypeCloudwatch || cw.BucketName != nil {
		t.Fatalf("cloudwatch logging = %+v", cw)
	}

	off, err := client.DisableLogging(ctx, &awsredshift.DisableLoggingInput{ClusterIdentifier: id})
	noErr(t, err)

	if aws.ToBool(off.LoggingEnabled) {
		t.Fatal("logging still enabled")
	}

	_, err = client.DisableLogging(ctx, &awsredshift.DisableLoggingInput{ClusterIdentifier: aws.String("nope")})
	wantFault(t, err, "ClusterNotFound", http.StatusNotFound)
}

func TestSDKRedshiftModifySubnetGroup(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	first, second := testSubnets(t, client, 1), testSubnets(t, client, 2)
	name := aws.String("sng")

	_, err := client.CreateClusterSubnetGroup(ctx, &awsredshift.CreateClusterSubnetGroupInput{
		ClusterSubnetGroupName: name, Description: aws.String("old"), SubnetIds: first,
	})
	noErr(t, err)

	out, err := client.ModifyClusterSubnetGroup(ctx, &awsredshift.ModifyClusterSubnetGroupInput{ClusterSubnetGroupName: name, SubnetIds: second})
	noErr(t, err)

	if g := out.ClusterSubnetGroup; len(g.Subnets) != 2 || aws.ToString(g.Description) != "old" {
		t.Fatalf("modified group = %+v", g)
	}

	_, err = client.ModifyClusterSubnetGroup(ctx, &awsredshift.ModifyClusterSubnetGroupInput{
		ClusterSubnetGroupName: name, SubnetIds: []string{"subnet-missing"},
	})
	wantFault(t, err, "InvalidSubnet", http.StatusBadRequest)

	// Subnets from two VPCs.
	_, err = client.ModifyClusterSubnetGroup(ctx, &awsredshift.ModifyClusterSubnetGroupInput{
		ClusterSubnetGroupName: name, SubnetIds: append(first, second...),
	})
	wantFault(t, err, "InvalidSubnet", http.StatusBadRequest)

	_, err = client.ModifyClusterSubnetGroup(ctx, &awsredshift.ModifyClusterSubnetGroupInput{
		ClusterSubnetGroupName: aws.String("nope"), SubnetIds: second,
	})

	var missing *rstypes.ClusterSubnetGroupNotFoundFault
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want ClusterSubnetGroupNotFoundFault", err)
	}

	desc, err := client.DescribeClusterSubnetGroups(ctx, &awsredshift.DescribeClusterSubnetGroupsInput{ClusterSubnetGroupName: name})
	noErr(t, err)

	if len(desc.ClusterSubnetGroups[0].Subnets) != 2 {
		t.Fatalf("a rejected change was stored: %+v", desc.ClusterSubnetGroups[0])
	}
}

func TestSDKRedshiftSecurityGroups(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	name := aws.String("sg1")

	_, err := client.CreateClusterSecurityGroup(ctx, &awsredshift.CreateClusterSecurityGroupInput{
		ClusterSecurityGroupName: name, Description: aws.String("d"),
		Tags: []rstypes.Tag{{Key: aws.String("env"), Value: aws.String("dev")}},
	})
	noErr(t, err)

	_, err = client.AuthorizeClusterSecurityGroupIngress(ctx, &awsredshift.AuthorizeClusterSecurityGroupIngressInput{
		ClusterSecurityGroupName: name, CIDRIP: aws.String("10.0.0.0/8"),
	})
	noErr(t, err)
	_, err = client.AuthorizeClusterSecurityGroupIngress(ctx, &awsredshift.AuthorizeClusterSecurityGroupIngressInput{
		ClusterSecurityGroupName: name, EC2SecurityGroupName: aws.String("web"), EC2SecurityGroupOwnerId: aws.String("123456789012"),
	})
	noErr(t, err)

	desc, err := client.DescribeClusterSecurityGroups(ctx, &awsredshift.DescribeClusterSecurityGroupsInput{TagKeys: []string{"env"}})
	noErr(t, err)

	if len(desc.ClusterSecurityGroups) != 1 {
		t.Fatalf("groups = %+v, want only sg1", desc.ClusterSecurityGroups)
	}

	sg := desc.ClusterSecurityGroups[0]
	if aws.ToString(sg.IPRanges[0].CIDRIP) != "10.0.0.0/8" || aws.ToString(sg.EC2SecurityGroups[0].EC2SecurityGroupName) != "web" ||
		aws.ToString(sg.Tags[0].Value) != "dev" {
		t.Fatalf("group = %+v", sg)
	}

	_, err = client.RevokeClusterSecurityGroupIngress(ctx, &awsredshift.RevokeClusterSecurityGroupIngressInput{
		ClusterSecurityGroupName: name, CIDRIP: aws.String("192.168.0.0/16"),
	})
	wantFault(t, err, "AuthorizationNotFound", http.StatusNotFound)
	_, err = client.RevokeClusterSecurityGroupIngress(ctx, &awsredshift.RevokeClusterSecurityGroupIngressInput{
		ClusterSecurityGroupName: name, CIDRIP: aws.String("10.0.0.0/8"),
	})
	noErr(t, err)
	_, err = client.DeleteClusterSecurityGroup(ctx, &awsredshift.DeleteClusterSecurityGroupInput{ClusterSecurityGroupName: name})
	noErr(t, err)
	_, err = client.DeleteClusterSecurityGroup(ctx, &awsredshift.DeleteClusterSecurityGroupInput{ClusterSecurityGroupName: name})
	wantFault(t, err, "ClusterSecurityGroupNotFound", http.StatusNotFound)
}

func TestSDKRedshiftCatalogAndReservedNodes(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	versions, err := client.DescribeClusterVersions(ctx, &awsredshift.DescribeClusterVersionsInput{})
	noErr(t, err)

	if len(versions.ClusterVersions) != 1 || aws.ToString(versions.ClusterVersions[0].ClusterVersion) != "1.0" {
		t.Fatalf("versions = %+v", versions.ClusterVersions)
	}

	options, err := client.DescribeOrderableClusterOptions(ctx, &awsredshift.DescribeOrderableClusterOptionsInput{NodeType: aws.String("ra3.4xlarge")})
	noErr(t, err)

	if o := options.OrderableClusterOptions; len(o) != 1 || aws.ToString(o[0].ClusterType) != "multi-node" || len(o[0].AvailabilityZones) != 3 {
		t.Fatalf("options = %+v", o)
	}

	for _, z := range options.OrderableClusterOptions[0].AvailabilityZones {
		if len(z.SupportedPlatforms) != 1 || aws.ToString(z.SupportedPlatforms[0].Name) != "VPC" {
			t.Fatalf("zone = %+v, want platform VPC", z)
		}
	}

	var offerings []rstypes.ReservedNodeOffering

	pages := awsredshift.NewDescribeReservedNodeOfferingsPaginator(client, &awsredshift.DescribeReservedNodeOfferingsInput{MaxRecords: aws.Int32(20)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		noErr(t, err)

		offerings = append(offerings, page.ReservedNodeOfferings...)
	}

	seen, hourly := map[string]bool{}, 0
	for _, o := range offerings {
		seen[aws.ToString(o.ReservedNodeOfferingId)] = true

		if o.ReservedNodeOfferingType != rstypes.ReservedNodeOfferingTypeRegular || aws.ToString(o.CurrencyCode) != "USD" {
			t.Fatalf("offering = %+v, want a regular one in USD", o)
		}

		for _, c := range o.RecurringCharges {
			if aws.ToString(c.RecurringChargeFrequency) == "Hourly" && aws.ToFloat64(c.RecurringChargeAmount) > 0 {
				hourly++
			}
		}
	}

	if hourly != 32 {
		t.Fatalf("%d offerings have an hourly charge, want 32", hourly)
	}

	if len(seen) != 48 || len(offerings) != 48 {
		t.Fatalf("offerings = %d (%d distinct), want 48", len(offerings), len(seen))
	}

	bought, err := client.PurchaseReservedNodeOffering(ctx, &awsredshift.PurchaseReservedNodeOfferingInput{
		ReservedNodeOfferingId: offerings[0].ReservedNodeOfferingId, NodeCount: aws.Int32(2),
	})
	noErr(t, err)

	nodes, err := client.DescribeReservedNodes(ctx, &awsredshift.DescribeReservedNodesInput{ReservedNodeId: bought.ReservedNode.ReservedNodeId})
	noErr(t, err)

	n := nodes.ReservedNodes[0]
	if aws.ToInt32(n.NodeCount) != 2 || aws.ToString(n.State) != "active" || n.StartTime == nil ||
		aws.ToString(n.NodeType) != aws.ToString(offerings[0].NodeType) {
		t.Fatalf("reserved node = %+v", n)
	}

	_, err = client.PurchaseReservedNodeOffering(ctx, &awsredshift.PurchaseReservedNodeOfferingInput{ReservedNodeOfferingId: aws.String("nope")})
	wantFault(t, err, "ReservedNodeOfferingNotFound", http.StatusNotFound)
}

func TestSDKRedshiftScheduledActions(t *testing.T) {
	cloud, fc, cfg := fullServer(t)
	ctx := context.Background()
	client := awsredshift.NewFromConfig(cfg)

	mustCluster(t, client, "c1")

	create := &awsredshift.CreateScheduledActionInput{
		ScheduledActionName: aws.String("grow"), IamRole: aws.String(schedulerRole), Schedule: aws.String("cron(0 10 * * ? *)"),
		StartTime: aws.Time(fc.Now()), EndTime: aws.Time(fc.Now().Add(72 * time.Hour)),
		TargetAction: &rstypes.ScheduledActionType{
			ResizeCluster: &rstypes.ResizeClusterMessage{ClusterIdentifier: aws.String("c1"), NumberOfNodes: aws.Int32(4), Classic: aws.Bool(false)},
		},
	}

	made, err := client.CreateScheduledAction(ctx, create)
	noErr(t, err)

	if made.State != rstypes.ScheduledActionStateActive || len(made.NextInvocations) != 3 ||
		aws.ToInt32(made.TargetAction.ResizeCluster.NumberOfNodes) != 4 {
		t.Fatalf("created = %+v", made)
	}

	_, err = client.CreateScheduledAction(ctx, create)
	wantFault(t, err, "ScheduledActionAlreadyExists", http.StatusBadRequest)

	fc.Advance(10 * time.Hour)

	for _, tick := range cloud.Tickables() {
		tick.Tick(ctx, fc.Now())
	}

	desc, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: aws.String("c1")})
	noErr(t, err)

	if got := aws.ToInt32(desc.Clusters[0].NumberOfNodes); got != 4 {
		t.Fatalf("nodes after the scheduled resize = %d, want 4", got)
	}

	off, err := client.ModifyScheduledAction(ctx, &awsredshift.ModifyScheduledActionInput{
		ScheduledActionName: aws.String("grow"), Enable: aws.Bool(false),
		TargetAction: &rstypes.ScheduledActionType{PauseCluster: &rstypes.PauseClusterMessage{ClusterIdentifier: aws.String("c1")}},
	})
	noErr(t, err)

	if off.State != rstypes.ScheduledActionStateDisabled || off.TargetAction.PauseCluster == nil || off.TargetAction.ResizeCluster != nil {
		t.Fatalf("modified = %+v", off)
	}

	list, err := client.DescribeScheduledActions(ctx, &awsredshift.DescribeScheduledActionsInput{
		TargetActionType: rstypes.ScheduledActionTypeValuesPauseCluster, Active: aws.Bool(false),
		Filters: []rstypes.ScheduledActionFilter{{Name: rstypes.ScheduledActionFilterNameClusterIdentifier, Values: []string{"c1"}}},
	})
	noErr(t, err)

	if len(list.ScheduledActions) != 1 || aws.ToString(list.ScheduledActions[0].IamRole) != schedulerRole {
		t.Fatalf("listed = %+v", list.ScheduledActions)
	}

	_, err = client.ModifyScheduledAction(ctx, &awsredshift.ModifyScheduledActionInput{
		ScheduledActionName: aws.String("grow"), Schedule: aws.String("rate(1 day)"),
	})
	wantFault(t, err, "InvalidSchedule", http.StatusBadRequest)

	_, err = client.DeleteScheduledAction(ctx, &awsredshift.DeleteScheduledActionInput{ScheduledActionName: aws.String("grow")})
	noErr(t, err)
	_, err = client.DeleteScheduledAction(ctx, &awsredshift.DeleteScheduledActionInput{ScheduledActionName: aws.String("grow")})
	wantFault(t, err, "ScheduledActionNotFound", http.StatusBadRequest)
}

func TestSDKRedshiftResizeCluster(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCluster(t, client, "c1")

	out, err := client.ResizeCluster(ctx, &awsredshift.ResizeClusterInput{
		ClusterIdentifier: aws.String("c1"), NodeType: aws.String("ra3.4xlarge"), NumberOfNodes: aws.Int32(3),
	})
	noErr(t, err)

	if aws.ToInt32(out.Cluster.NumberOfNodes) != 3 || aws.ToString(out.Cluster.NodeType) != "ra3.4xlarge" {
		t.Fatalf("resized = %+v", out.Cluster)
	}

	_, err = client.ResizeCluster(ctx, &awsredshift.ResizeClusterInput{ClusterIdentifier: aws.String("nope"), NumberOfNodes: aws.Int32(3)})
	wantFault(t, err, "ClusterNotFound", http.StatusNotFound)
}

// TestSDKRedshiftEventsAndDelivery checks the event list, its paging, and that
// a subscription delivers to SQS through SNS.
func TestSDKRedshiftEventsAndDelivery(t *testing.T) {
	_, _, cfg := fullServer(t)
	ctx := context.Background()
	client, snsc, sqsc := awsredshift.NewFromConfig(cfg), awssns.NewFromConfig(cfg), awssqs.NewFromConfig(cfg)

	topic, err := snsc.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("rs")})
	noErr(t, err)
	queue, err := sqsc.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("rs")})
	noErr(t, err)
	attrs, err := sqsc.GetQueueAttributes(ctx, &awssqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	noErr(t, err)
	_, err = snsc.Subscribe(ctx, &awssns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: aws.String(attrs.Attributes["QueueArn"]),
	})
	noErr(t, err)
	_, err = client.CreateEventSubscription(ctx, &awsredshift.CreateEventSubscriptionInput{
		SubscriptionName: aws.String("sub"), SnsTopicArn: topic.TopicArn, SourceType: aws.String("cluster"),
	})
	noErr(t, err)

	mustCluster(t, client, "c1")

	msgs, err := sqsc.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, MaxNumberOfMessages: 10})
	noErr(t, err)

	if len(msgs.Messages) != 1 || !strings.Contains(aws.ToString(msgs.Messages[0].Body), "REDSHIFT-EVENT-2000") {
		t.Fatalf("messages = %+v, want one created event", msgs.Messages)
	}

	for range 24 {
		_, err = client.RebootCluster(ctx, &awsredshift.RebootClusterInput{ClusterIdentifier: aws.String("c1")})
		noErr(t, err)
	}

	total := 0

	pages := awsredshift.NewDescribeEventsPaginator(client, &awsredshift.DescribeEventsInput{
		SourceType: rstypes.SourceTypeCluster, SourceIdentifier: aws.String("c1"), MaxRecords: aws.Int32(20),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		noErr(t, err)

		total += len(page.Events)

		for _, e := range page.Events {
			if e.Date == nil || aws.ToString(e.SourceIdentifier) != "c1" || e.SourceType != rstypes.SourceTypeCluster ||
				len(e.EventCategories) != 1 {
				t.Fatalf("event = %+v", e)
			}
		}
	}

	if total != 25 {
		t.Fatalf("events = %d, want 25", total)
	}

	_, err = client.DescribeEvents(ctx, &awsredshift.DescribeEventsInput{SourceIdentifier: aws.String("c1")})
	wantFault(t, err, "InvalidParameterCombination", http.StatusBadRequest)
}

func TestSDKRedshiftModifyKmsRetentionAndPassword(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	id := aws.String("c1")

	mustCluster(t, client, "c1")

	_, err := client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: id, Encrypted: aws.Bool(true), KmsKeyId: aws.String("key-1"), ManualSnapshotRetentionPeriod: aws.Int32(9),
	})
	noErr(t, err)

	desc, err := client.DescribeClusters(ctx, &awsredshift.DescribeClustersInput{ClusterIdentifier: id})
	noErr(t, err)

	if c := desc.Clusters[0]; aws.ToString(c.KmsKeyId) != "key-1" || aws.ToInt32(c.ManualSnapshotRetentionPeriod) != 9 {
		t.Fatalf("cluster = %+v", c)
	}

	_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{ClusterIdentifier: id, MasterUserPassword: aws.String("nodigits")})
	wantFault(t, err, "InvalidParameterValue", http.StatusBadRequest)
	_, err = client.ModifyCluster(ctx, &awsredshift.ModifyClusterInput{
		ClusterIdentifier: id, Encrypted: aws.Bool(false), KmsKeyId: aws.String("key-1"),
	})
	wantFault(t, err, "InvalidParameterCombination", http.StatusBadRequest)
}

func TestSDKRedshiftRestoreOverrides(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	mustCluster(t, client, "src")

	snap, err := client.CreateClusterSnapshot(ctx, &awsredshift.CreateClusterSnapshotInput{
		ClusterIdentifier: aws.String("src"), SnapshotIdentifier: aws.String("s1"),
	})
	noErr(t, err)

	_, err = client.CreateClusterSubnetGroup(ctx, &awsredshift.CreateClusterSubnetGroupInput{
		ClusterSubnetGroupName: aws.String("sng"), Description: aws.String("d"), SubnetIds: testSubnets(t, client, 1),
	})
	noErr(t, err)

	out, err := client.RestoreFromClusterSnapshot(ctx, &awsredshift.RestoreFromClusterSnapshotInput{
		ClusterIdentifier: aws.String("new"), SnapshotArn: snap.Snapshot.SnapshotArn,
		NodeType: aws.String("ra3.4xlarge"), NumberOfNodes: aws.Int32(3), Port: aws.Int32(5440),
		Encrypted: aws.Bool(true), PubliclyAccessible: aws.Bool(true), ClusterSubnetGroupName: aws.String("sng"),
		VpcSecurityGroupIds: []string{"sg-1"}, IamRoles: []string{schedulerRole}, AllowVersionUpgrade: aws.Bool(false),
		AutomatedSnapshotRetentionPeriod: aws.Int32(5), ManualSnapshotRetentionPeriod: aws.Int32(6),
		MaintenanceTrackName: aws.String("trailing"), PreferredMaintenanceWindow: aws.String("sun:01:00-sun:01:30"),
	})
	noErr(t, err)

	c := out.Cluster
	if aws.ToString(c.NodeType) != "ra3.4xlarge" || aws.ToInt32(c.NumberOfNodes) != 3 || aws.ToInt32(c.Endpoint.Port) != 5440 ||
		!aws.ToBool(c.Encrypted) || !aws.ToBool(c.PubliclyAccessible) || aws.ToString(c.ClusterSubnetGroupName) != "sng" ||
		len(c.VpcSecurityGroups) != 1 || len(c.IamRoles) != 1 || aws.ToBool(c.AllowVersionUpgrade) ||
		aws.ToInt32(c.AutomatedSnapshotRetentionPeriod) != 5 || aws.ToInt32(c.ManualSnapshotRetentionPeriod) != 6 ||
		aws.ToString(c.MaintenanceTrackName) != "trailing" || aws.ToString(c.PreferredMaintenanceWindow) != "sun:01:00-sun:01:30" {
		t.Fatalf("restored = %+v", c)
	}

	_, err = client.RestoreFromClusterSnapshot(ctx, &awsredshift.RestoreFromClusterSnapshotInput{
		ClusterIdentifier: aws.String("bad"), SnapshotIdentifier: aws.String("s1"), ClusterParameterGroupName: aws.String("nope"),
	})
	wantFault(t, err, "ClusterParameterGroupNotFound", http.StatusNotFound)
	_, err = client.RestoreFromClusterSnapshot(ctx, &awsredshift.RestoreFromClusterSnapshotInput{ClusterIdentifier: aws.String("bad")})
	wantFault(t, err, "InvalidParameterCombination", http.StatusBadRequest)
}

func TestSDKRedshiftDescribeTagsAcrossResources(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	tag := func(k, v string) rstypes.Tag { return rstypes.Tag{Key: aws.String(k), Value: aws.String(v)} }

	_, err := client.CreateCluster(ctx, &awsredshift.CreateClusterInput{
		ClusterIdentifier: aws.String("c1"), NodeType: aws.String("ra3.large"), MasterUsername: aws.String("admin"),
		MasterUserPassword: aws.String("Passw0rd1"), Tags: []rstypes.Tag{tag("env", "dev"), tag("team", "a")},
	})
	noErr(t, err)
	_, err = client.CreateClusterParameterGroup(ctx, &awsredshift.CreateClusterParameterGroupInput{
		ParameterGroupName: aws.String("pg"), ParameterGroupFamily: aws.String("redshift-1.0"), Description: aws.String("d"),
		Tags: []rstypes.Tag{tag("env", "prod")},
	})
	noErr(t, err)

	all, err := client.DescribeTags(ctx, &awsredshift.DescribeTagsInput{})
	noErr(t, err)

	if len(all.TaggedResources) != 3 {
		t.Fatalf("tags = %d, want 3", len(all.TaggedResources))
	}

	byType, err := client.DescribeTags(ctx, &awsredshift.DescribeTagsInput{ResourceType: aws.String("cluster"), TagKeys: []string{"env"}})
	noErr(t, err)

	if len(byType.TaggedResources) != 1 || aws.ToString(byType.TaggedResources[0].ResourceType) != "cluster" ||
		aws.ToString(byType.TaggedResources[0].Tag.Value) != "dev" {
		t.Fatalf("cluster tags = %+v", byType.TaggedResources)
	}

	byValue, err := client.DescribeTags(ctx, &awsredshift.DescribeTagsInput{TagValues: []string{"prod"}})
	noErr(t, err)

	if len(byValue.TaggedResources) != 1 || aws.ToString(byValue.TaggedResources[0].ResourceType) != "parameter group" {
		t.Fatalf("prod tags = %+v", byValue.TaggedResources)
	}

	_, err = client.DescribeTags(ctx, &awsredshift.DescribeTagsInput{ResourceType: aws.String("bogus")})
	wantFault(t, err, "InvalidParameterValue", http.StatusBadRequest)
}
