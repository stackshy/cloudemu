package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
)

func slowLogToGroup(group string, enabled bool) ectypes.LogDeliveryConfigurationRequest {
	return ectypes.LogDeliveryConfigurationRequest{
		LogType: ectypes.LogTypeSlowLog, DestinationType: ectypes.DestinationTypeCloudWatchLogs,
		LogFormat: ectypes.LogFormatJson, Enabled: aws.Bool(enabled),
		DestinationDetails: &ectypes.DestinationDetails{
			CloudWatchLogsDetails: &ectypes.CloudWatchLogsDestinationDetails{LogGroup: aws.String(group)},
		},
	}
}

func describeRG(t *testing.T, client *awselasticache.Client, id string) ectypes.ReplicationGroup {
	t.Helper()

	out, err := client.DescribeReplicationGroups(context.Background(), &awselasticache.DescribeReplicationGroupsInput{
		ReplicationGroupId: aws.String(id),
	})
	if err != nil || len(out.ReplicationGroups) != 1 {
		t.Fatalf("DescribeReplicationGroups %s = %+v, %v", id, out, err)
	}

	return out.ReplicationGroups[0]
}

// TestSDKReplicationGroupSettingsRoundTrip checks the encryption, backup and
// log delivery settings of a replication group are echoed on describe, on its
// member clusters, and after ModifyReplicationGroup.
func TestSDKReplicationGroupSettingsRoundTrip(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("x"),
		AtRestEncryptionEnabled: aws.Bool(true), TransitEncryptionEnabled: aws.Bool(true),
		AuthToken: aws.String("abcdefghijklmnop1234"), KmsKeyId: aws.String("alias/cache"),
		SnapshotRetentionLimit: aws.Int32(5), SnapshotWindow: aws.String("03:00-04:00"),
		LogDeliveryConfigurations: []ectypes.LogDeliveryConfigurationRequest{slowLogToGroup("slow", true)},
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	rg := describeRG(t, client, "rg1")
	if !aws.ToBool(rg.AtRestEncryptionEnabled) || !aws.ToBool(rg.TransitEncryptionEnabled) || !aws.ToBool(rg.AuthTokenEnabled) ||
		aws.ToString(rg.KmsKeyId) != "alias/cache" || aws.ToInt32(rg.SnapshotRetentionLimit) != 5 ||
		aws.ToString(rg.SnapshotWindow) != "03:00-04:00" {
		t.Fatalf("settings not echoed: %+v", rg)
	}

	if len(rg.LogDeliveryConfigurations) != 1 || rg.LogDeliveryConfigurations[0].Status != ectypes.LogDeliveryConfigurationStatusActive ||
		aws.ToString(rg.LogDeliveryConfigurations[0].DestinationDetails.CloudWatchLogsDetails.LogGroup) != "slow" {
		t.Fatalf("log delivery = %+v", rg.LogDeliveryConfigurations)
	}

	members, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{CacheClusterId: aws.String("rg1-001")})
	if err != nil || len(members.CacheClusters) != 1 {
		t.Fatalf("DescribeCacheClusters = %+v, %v", members, err)
	}

	if m := members.CacheClusters[0]; !aws.ToBool(m.AtRestEncryptionEnabled) || !aws.ToBool(m.TransitEncryptionEnabled) ||
		!aws.ToBool(m.AuthTokenEnabled) {
		t.Fatalf("member cluster encryption flags = %+v", m)
	}

	if _, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), SnapshotRetentionLimit: aws.Int32(7),
		LogDeliveryConfigurations: []ectypes.LogDeliveryConfigurationRequest{slowLogToGroup("slow", false)},
	}); err != nil {
		t.Fatalf("ModifyReplicationGroup: %v", err)
	}

	rg = describeRG(t, client, "rg1")
	if aws.ToInt32(rg.SnapshotRetentionLimit) != 7 || aws.ToString(rg.SnapshotWindow) != "03:00-04:00" ||
		len(rg.LogDeliveryConfigurations) != 0 {
		t.Fatalf("after modify: retention %d window %q log delivery %+v",
			aws.ToInt32(rg.SnapshotRetentionLimit), aws.ToString(rg.SnapshotWindow), rg.LogDeliveryConfigurations)
	}
}

func TestSDKReplicationGroupSettingsValidation(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	create := func(in awselasticache.CreateReplicationGroupInput) error {
		in.ReplicationGroupId, in.ReplicationGroupDescription = aws.String("bad"), aws.String("x")
		_, err := client.CreateReplicationGroup(ctx, &in)

		return err
	}

	requireCode(t, create(awselasticache.CreateReplicationGroupInput{AuthToken: aws.String("abcdefghijklmnop1234")}),
		"InvalidParameterCombination")
	requireCode(t, create(awselasticache.CreateReplicationGroupInput{SnapshotRetentionLimit: aws.Int32(36)}),
		"InvalidParameterValue")
	requireCode(t, create(awselasticache.CreateReplicationGroupInput{SnapshotWindow: aws.String("3am")}),
		"InvalidParameterValue")

	bad := slowLogToGroup("slow", true)
	bad.LogFormat = "xml"
	requireCode(t, create(awselasticache.CreateReplicationGroupInput{
		LogDeliveryConfigurations: []ectypes.LogDeliveryConfigurationRequest{bad},
	}), "InvalidParameterValue")

	if _, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg2"), ReplicationGroupDescription: aws.String("first"),
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	// A rejected settings change leaves the group, description included, as it was.
	_, err := client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg2"), ReplicationGroupDescription: aws.String("second"),
		SnapshotRetentionLimit: aws.Int32(99),
	})
	requireCode(t, err, "InvalidParameterValue")

	if rg := describeRG(t, client, "rg2"); aws.ToString(rg.Description) != "first" || aws.ToInt32(rg.SnapshotRetentionLimit) != 0 {
		t.Fatalf("rejected modify changed the group: %+v", rg)
	}

	// A parameter group change in the same rejected call is not applied either.
	if _, err = client.CreateCacheParameterGroup(ctx, &awselasticache.CreateCacheParameterGroupInput{
		CacheParameterGroupName: aws.String("pg2"), CacheParameterGroupFamily: aws.String("redis7"), Description: aws.String("x"),
	}); err != nil {
		t.Fatalf("CreateCacheParameterGroup: %v", err)
	}

	_, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg2"), CacheParameterGroupName: aws.String("pg2"), SnapshotWindow: aws.String("3am"),
	})
	requireCode(t, err, "InvalidParameterValue")
	requireMemberGroup(t, client, "rg2-001", "default.redis7")
}
