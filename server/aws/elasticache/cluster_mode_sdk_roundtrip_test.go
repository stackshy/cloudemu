package elasticache_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func createClusterModeRG(t *testing.T, client *awselasticache.Client, id string, shards, replicas int32) *ectypes.ReplicationGroup {
	t.Helper()

	out, err := client.CreateReplicationGroup(context.Background(), &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String(id), ReplicationGroupDescription: aws.String("d"),
		NumNodeGroups: aws.Int32(shards), ReplicasPerNodeGroup: aws.Int32(replicas),
		AutomaticFailoverEnabled: aws.Bool(true), CacheParameterGroupName: aws.String("default.redis7.cluster.on"),
	})
	require.NoError(t, err)

	return out.ReplicationGroup
}

func memberIDs(rg *ectypes.ReplicationGroup) []string { return rg.MemberClusters }

func TestSDKClusterModeCreate(t *testing.T) {
	client := newSDKClient(t)
	rg := createClusterModeRG(t, client, "cm", 2, 1)

	assert.Equal(t, []string{"cm-0001-001", "cm-0001-002", "cm-0002-001", "cm-0002-002"}, memberIDs(rg))
	assert.True(t, aws.ToBool(rg.ClusterEnabled))
	assert.Equal(t, ectypes.ClusterModeEnabled, rg.ClusterMode)
	require.NotNil(t, rg.ConfigurationEndpoint)
	assert.Contains(t, aws.ToString(rg.ConfigurationEndpoint.Address), "clustercfg.cm.")
	require.Len(t, rg.NodeGroups, 2)
	assert.Equal(t, "0-8191", aws.ToString(rg.NodeGroups[0].Slots))
	assert.Equal(t, "8192-16383", aws.ToString(rg.NodeGroups[1].Slots))
	assert.Nil(t, rg.NodeGroups[0].PrimaryEndpoint)
	assert.Equal(t, ectypes.MultiAZStatusDisabled, rg.MultiAZ)

	// Member clusters are describable and honor ShowCacheClustersNotInReplicationGroups.
	clusters, err := client.DescribeCacheClusters(context.Background(), &awselasticache.DescribeCacheClustersInput{
		CacheClusterId: aws.String("cm-0002-002"),
	})
	require.NoError(t, err)
	assert.Equal(t, "cm", aws.ToString(clusters.CacheClusters[0].ReplicationGroupId))

	all, err := client.DescribeCacheClusters(context.Background(), &awselasticache.DescribeCacheClustersInput{
		ShowCacheClustersNotInReplicationGroups: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Empty(t, all.CacheClusters)
}

func TestSDKClusterModeCreateErrors(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	base := func(id string) *awselasticache.CreateReplicationGroupInput {
		return &awselasticache.CreateReplicationGroupInput{
			ReplicationGroupId: aws.String(id), ReplicationGroupDescription: aws.String("d"),
		}
	}

	in := base("a")
	in.NumNodeGroups = aws.Int32(2)
	_, err := client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "InvalidParameterCombination")

	in = base("a")
	in.NumNodeGroups, in.AutomaticFailoverEnabled, in.NumCacheClusters = aws.Int32(2), aws.Bool(true), aws.Int32(2)
	_, err = client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "InvalidParameterCombination")

	in = base("a")
	in.NumNodeGroups, in.AutomaticFailoverEnabled = aws.Int32(91), aws.Bool(true)
	_, err = client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "NodeGroupsPerReplicationGroupQuotaExceeded")

	in = base("a")
	in.NumNodeGroups, in.AutomaticFailoverEnabled, in.ReplicasPerNodeGroup = aws.Int32(2), aws.Bool(true), aws.Int32(9)
	_, err = client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "InvalidParameterValue")

	in = base("a")
	in.NumNodeGroups, in.AutomaticFailoverEnabled = aws.Int32(0), aws.Bool(true)
	_, err = client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "InvalidParameterValue")

	in = base("a")
	in.MultiAZEnabled = aws.Bool(true)
	in.NumCacheClusters = aws.Int32(2)
	_, err = client.CreateReplicationGroup(ctx, in)
	requireCode(t, err, "InvalidParameterCombination")
}

func TestSDKNodeGroupConfiguration(t *testing.T) {
	client := newSDKClient(t)

	out, err := client.CreateReplicationGroup(context.Background(), &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("ng"), ReplicationGroupDescription: aws.String("d"),
		ClusterMode: ectypes.ClusterModeEnabled, AutomaticFailoverEnabled: aws.Bool(true),
		NodeGroupConfiguration: []ectypes.NodeGroupConfiguration{
			{NodeGroupId: aws.String("0001"), Slots: aws.String("0-4999"), ReplicaCount: aws.Int32(2),
				PrimaryAvailabilityZone: aws.String("us-east-1c"), ReplicaAvailabilityZones: []string{"us-east-1a", "us-east-1b"}},
			{NodeGroupId: aws.String("0002"), Slots: aws.String("5000-16383"), ReplicaCount: aws.Int32(0)},
		},
	})
	require.NoError(t, err)

	rg := out.ReplicationGroup
	assert.Equal(t, []string{"ng-0001-001", "ng-0001-002", "ng-0001-003", "ng-0002-001"}, rg.MemberClusters)
	assert.Equal(t, "5000-16383", aws.ToString(rg.NodeGroups[1].Slots))
	assert.Equal(t, "us-east-1c", aws.ToString(rg.NodeGroups[0].NodeGroupMembers[0].PreferredAvailabilityZone))

	_, err = client.CreateReplicationGroup(context.Background(), &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("bad"), ReplicationGroupDescription: aws.String("d"),
		ClusterMode: ectypes.ClusterModeEnabled, AutomaticFailoverEnabled: aws.Bool(true),
		NodeGroupConfiguration: []ectypes.NodeGroupConfiguration{{Slots: aws.String("0-10")}, {Slots: aws.String("11-20")}},
	})
	requireCode(t, err, "InvalidParameterValue")
}

func TestSDKModifyShardConfiguration(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	createClusterModeRG(t, client, "cm", 2, 1)

	out, err := client.ModifyReplicationGroupShardConfiguration(ctx, &awselasticache.ModifyReplicationGroupShardConfigurationInput{
		ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(3), ApplyImmediately: aws.Bool(true),
		ReshardingConfiguration: []ectypes.ReshardingConfiguration{
			{NodeGroupId: aws.String("0003"), PreferredAvailabilityZones: []string{"us-east-1b", "us-east-1c"}},
		},
	})
	require.NoError(t, err)
	require.Len(t, out.ReplicationGroup.NodeGroups, 3)
	assert.Equal(t, "10923-16383", aws.ToString(out.ReplicationGroup.NodeGroups[2].Slots))
	assert.Equal(t, "us-east-1b", aws.ToString(out.ReplicationGroup.NodeGroups[2].NodeGroupMembers[0].PreferredAvailabilityZone))

	out, err = client.ModifyReplicationGroupShardConfiguration(ctx, &awselasticache.ModifyReplicationGroupShardConfigurationInput{
		ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(2), ApplyImmediately: aws.Bool(true),
		NodeGroupsToRemove: []string{"0002"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"cm-0001-001", "cm-0001-002", "cm-0003-001", "cm-0003-002"}, out.ReplicationGroup.MemberClusters)

	out, err = client.ModifyReplicationGroupShardConfiguration(ctx, &awselasticache.ModifyReplicationGroupShardConfigurationInput{
		ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(1), ApplyImmediately: aws.Bool(true),
		NodeGroupsToRetain: []string{"0003"},
	})
	require.NoError(t, err)
	assert.Equal(t, "0-16383", aws.ToString(out.ReplicationGroup.NodeGroups[0].Slots))

	// Errors.
	for _, tc := range []struct {
		name string
		in   awselasticache.ModifyReplicationGroupShardConfigurationInput
		code string
	}{
		{"not found", awselasticache.ModifyReplicationGroupShardConfigurationInput{
			ReplicationGroupId: aws.String("nope"), NodeGroupCount: aws.Int32(2), ApplyImmediately: aws.Bool(true)}, "ReplicationGroupNotFoundFault"},
		{"apply immediately false", awselasticache.ModifyReplicationGroupShardConfigurationInput{
			ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(2), ApplyImmediately: aws.Bool(false)}, "InvalidParameterValue"},
		{"zero count", awselasticache.ModifyReplicationGroupShardConfigurationInput{
			ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(0), ApplyImmediately: aws.Bool(true)}, "InvalidParameterValue"},
		{"quota", awselasticache.ModifyReplicationGroupShardConfigurationInput{
			ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(500), ApplyImmediately: aws.Bool(true)},
			"NodeGroupsPerReplicationGroupQuotaExceeded"},
		{"balanced", awselasticache.ModifyReplicationGroupShardConfigurationInput{
			ReplicationGroupId: aws.String("cm"), NodeGroupCount: aws.Int32(1), ApplyImmediately: aws.Bool(true)}, "InvalidParameterValue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.ModifyReplicationGroupShardConfiguration(ctx, &tc.in)
			requireCode(t, err, tc.code)
		})
	}

	_, err = client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("plain"), ReplicationGroupDescription: aws.String("d"),
	})
	require.NoError(t, err)

	_, err = client.ModifyReplicationGroupShardConfiguration(ctx, &awselasticache.ModifyReplicationGroupShardConfigurationInput{
		ReplicationGroupId: aws.String("plain"), NodeGroupCount: aws.Int32(2), ApplyImmediately: aws.Bool(true),
	})
	requireCode(t, err, "InvalidParameterCombination")
}

func TestSDKReplicaCountAndFailover(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg"), ReplicationGroupDescription: aws.String("d"),
		NumCacheClusters: aws.Int32(2), AutomaticFailoverEnabled: aws.Bool(true), MultiAZEnabled: aws.Bool(true),
	})
	require.NoError(t, err)

	inc, err := client.IncreaseReplicaCount(ctx, &awselasticache.IncreaseReplicaCountInput{
		ReplicationGroupId: aws.String("rg"), NewReplicaCount: aws.Int32(3), ApplyImmediately: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Len(t, inc.ReplicationGroup.MemberClusters, 4)
	assert.Equal(t, ectypes.MultiAZStatusEnabled, inc.ReplicationGroup.MultiAZ)

	_, err = client.IncreaseReplicaCount(ctx, &awselasticache.IncreaseReplicaCountInput{
		ReplicationGroupId: aws.String("rg"), NewReplicaCount: aws.Int32(3), ApplyImmediately: aws.Bool(true),
	})
	requireCode(t, err, "NoOperationFault")

	_, err = client.DecreaseReplicaCount(ctx, &awselasticache.DecreaseReplicaCountInput{
		ReplicationGroupId: aws.String("rg"), NewReplicaCount: aws.Int32(0), ApplyImmediately: aws.Bool(true),
	})
	requireCode(t, err, "InvalidParameterValue")

	dec, err := client.DecreaseReplicaCount(ctx, &awselasticache.DecreaseReplicaCountInput{
		ReplicationGroupId: aws.String("rg"), NewReplicaCount: aws.Int32(1), ApplyImmediately: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Len(t, dec.ReplicationGroup.MemberClusters, 2)

	_, err = client.IncreaseReplicaCount(ctx, &awselasticache.IncreaseReplicaCountInput{
		ReplicationGroupId: aws.String("rg"), NewReplicaCount: aws.Int32(2), ApplyImmediately: aws.Bool(false),
	})
	requireCode(t, err, "InvalidParameterValue")

	fo, err := client.TestFailover(ctx, &awselasticache.TestFailoverInput{
		ReplicationGroupId: aws.String("rg"), NodeGroupId: aws.String("0001"),
	})
	require.NoError(t, err)

	roles := map[string]string{}
	for _, mem := range fo.ReplicationGroup.NodeGroups[0].NodeGroupMembers {
		roles[aws.ToString(mem.CacheClusterId)] = aws.ToString(mem.CurrentRole)
	}

	assert.Equal(t, map[string]string{"rg-001": "replica", "rg-002": "primary"}, roles)

	_, err = client.TestFailover(ctx, &awselasticache.TestFailoverInput{ReplicationGroupId: aws.String("rg"), NodeGroupId: aws.String("0009")})
	requireCode(t, err, "NodeGroupNotFoundFault")

	_, err = client.TestFailover(ctx, &awselasticache.TestFailoverInput{ReplicationGroupId: aws.String("zz"), NodeGroupId: aws.String("0001")})
	requireCode(t, err, "ReplicationGroupNotFoundFault")

	ev, err := client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{
		SourceType: ectypes.SourceTypeReplicationGroup, SourceIdentifier: aws.String("rg"),
	})
	require.NoError(t, err)

	var msgs []string
	for _, e := range ev.Events {
		msgs = append(msgs, aws.ToString(e.Message))
		assert.Equal(t, ectypes.SourceTypeReplicationGroup, e.SourceType)
		assert.NotNil(t, e.Date)
	}

	assert.Contains(t, msgs, "Replication group rg created")
	assert.Contains(t, msgs, "Test Failover API called for node group 0001")
	assert.Contains(t, msgs, "Failover from primary node rg-001 to replica node rg-002 completed")
}

func TestSDKDescribeEventsParams(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	now := time.Now()

	_, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{CacheClusterId: aws.String("c1")})
	require.NoError(t, err)

	ev, err := client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{
		SourceType: ectypes.SourceTypeCacheCluster, SourceIdentifier: aws.String("c1"), Duration: aws.Int32(30),
	})
	require.NoError(t, err)
	require.Len(t, ev.Events, 2)
	assert.Equal(t, "Cache cluster created", aws.ToString(ev.Events[0].Message))
	assert.Equal(t, "Added cache node 0001 in availability zone us-east-1a", aws.ToString(ev.Events[1].Message))

	// The ElastiCache reference does not require SourceType with SourceIdentifier.
	ev, err = client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{SourceIdentifier: aws.String("c1")})
	require.NoError(t, err)
	assert.Len(t, ev.Events, 2)

	_, err = client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{StartTime: aws.Time(now), EndTime: aws.Time(now.Add(-time.Hour))})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{Duration: aws.Int32(30), StartTime: aws.Time(now)})
	requireCode(t, err, "InvalidParameterCombination")

	ev, err = client.DescribeEvents(ctx, &awselasticache.DescribeEventsInput{StartTime: aws.Time(now.AddDate(-1, 0, 0)), EndTime: aws.Time(now.AddDate(-1, 0, 1))})
	require.NoError(t, err)
	assert.Empty(t, ev.Events)
}

func TestSDKDescribePagination(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t", "u", "v"} {
		_, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{CacheClusterId: aws.String("c-" + id)})
		require.NoError(t, err)
	}

	first, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{MaxRecords: aws.Int32(20)})
	require.NoError(t, err)
	assert.Len(t, first.CacheClusters, 20)
	require.NotNil(t, first.Marker)

	second, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{MaxRecords: aws.Int32(20), Marker: first.Marker})
	require.NoError(t, err)
	assert.Len(t, second.CacheClusters, 2)
	assert.Nil(t, second.Marker)
	assert.Equal(t, "c-u", aws.ToString(second.CacheClusters[0].CacheClusterId))

	all, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{})
	require.NoError(t, err)
	assert.Len(t, all.CacheClusters, 22)
	assert.Nil(t, all.Marker)

	pager := awselasticache.NewDescribeCacheClustersPaginator(client, &awselasticache.DescribeCacheClustersInput{MaxRecords: aws.Int32(20)})
	pages := 0

	for pager.HasMorePages() {
		_, err = pager.NextPage(ctx)
		require.NoError(t, err)

		pages++
	}

	assert.Equal(t, 2, pages)

	_, err = client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{MaxRecords: aws.Int32(5)})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{Marker: aws.String("garbage")})
	requireCode(t, err, "InvalidParameterValue")

	rgs, err := client.DescribeReplicationGroups(ctx, &awselasticache.DescribeReplicationGroupsInput{MaxRecords: aws.Int32(100)})
	require.NoError(t, err)
	assert.Empty(t, rgs.ReplicationGroups)
}

// newIAMAndCacheClients wires both IAM and ElastiCache, which share the
// CreateUser/DeleteUser action names on the query wire.
func newIAMAndCacheClients(t *testing.T) (*awselasticache.Client, *awsiam.Client) {
	t.Helper()

	cloud := cloudemu.NewAWS()
	srv := awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache, IAM: cloud.IAM, EC2: cloud.EC2})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	require.NoError(t, err)

	return awselasticache.NewFromConfig(cfg, func(o *awselasticache.Options) { o.BaseEndpoint = aws.String(ts.URL) }),
		awsiam.NewFromConfig(cfg, func(o *awsiam.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func TestSDKCreateUserDoesNotCollideWithIAM(t *testing.T) {
	ec, iam := newIAMAndCacheClients(t)
	ctx := context.Background()

	_, err := iam.CreateUser(ctx, &awsiam.CreateUserInput{UserName: aws.String("same")})
	require.NoError(t, err)

	u, err := ec.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("same"), UserName: aws.String("same"), Engine: aws.String("redis"),
		AccessString: aws.String("on ~* +@all"), NoPasswordRequired: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Equal(t, "same", aws.ToString(u.UserId))

	got, err := iam.GetUser(ctx, &awsiam.GetUserInput{UserName: aws.String("same")})
	require.NoError(t, err)
	assert.Equal(t, "same", aws.ToString(got.User.UserName))

	_, err = ec.DeleteUser(ctx, &awselasticache.DeleteUserInput{UserId: aws.String("same")})
	require.NoError(t, err)

	_, err = iam.GetUser(ctx, &awsiam.GetUserInput{UserName: aws.String("same")})
	require.NoError(t, err, "the IAM user is untouched by the ElastiCache delete")
}

func TestUnsignedSharedUserVerbsRouteByVersion(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ElastiCache: cloud.ElastiCache, IAM: cloud.IAM, EC2: cloud.EC2}))
	t.Cleanup(ts.Close)

	post := func(body string) (int, string) {
		resp, err := http.Post(ts.URL, "application/x-www-form-urlencoded", strings.NewReader(body))
		require.NoError(t, err)

		defer resp.Body.Close()

		b, _ := io.ReadAll(resp.Body)

		return resp.StatusCode, string(b)
	}

	code, body := post("Action=CreateUser&Version=2010-05-08&UserName=bob")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "iam.amazonaws.com")

	code, body = post("Action=CreateUser&Version=2015-02-02&UserId=ec1&UserName=ec1&Engine=redis&AccessString=on+%7E*+%2B%40all&NoPasswordRequired=true")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "elasticache.amazonaws.com")

	code, body = post("Action=DeleteUser&Version=2010-05-08&UserName=bob")
	assert.Equal(t, http.StatusOK, code, body)

	code, body = post("Action=DeleteUser&Version=2015-02-02&UserId=ec1")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "<Status>deleting</Status>")
}

func TestSDKDecreaseReplicaCountClusterModeMultiAZ(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("maz"), ReplicationGroupDescription: aws.String("d"),
		NumNodeGroups: aws.Int32(2), ReplicasPerNodeGroup: aws.Int32(1),
		AutomaticFailoverEnabled: aws.Bool(true), MultiAZEnabled: aws.Bool(true),
		CacheParameterGroupName: aws.String("default.redis7.cluster.on"),
	})
	require.NoError(t, err)

	_, err = client.DecreaseReplicaCount(ctx, &awselasticache.DecreaseReplicaCountInput{
		ReplicationGroupId: aws.String("maz"), NewReplicaCount: aws.Int32(0), ApplyImmediately: aws.Bool(true),
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DecreaseReplicaCount(ctx, &awselasticache.DecreaseReplicaCountInput{
		ReplicationGroupId: aws.String("maz"), ApplyImmediately: aws.Bool(true),
		ReplicaConfiguration: []ectypes.ConfigureShard{{NodeGroupId: aws.String("0001"), NewReplicaCount: aws.Int32(0)}},
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DecreaseReplicaCount(ctx, &awselasticache.DecreaseReplicaCountInput{
		ReplicationGroupId: aws.String("maz"), ApplyImmediately: aws.Bool(true), ReplicasToRemove: []string{"maz-0002-002"},
	})
	requireCode(t, err, "InvalidParameterValue")

	out, err := client.DescribeReplicationGroups(ctx, &awselasticache.DescribeReplicationGroupsInput{ReplicationGroupId: aws.String("maz")})
	require.NoError(t, err)
	assert.Len(t, out.ReplicationGroups[0].MemberClusters, 4, "rejected requests change nothing")
}
