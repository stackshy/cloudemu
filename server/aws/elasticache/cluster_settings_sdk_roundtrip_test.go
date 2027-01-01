package elasticache_test

import (
	"context"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"

	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func mustSecurityGroup(t *testing.T, cloud *awsprovider.Provider, vpcID, name string) string {
	t.Helper()

	sg, err := cloud.VPC.CreateSecurityGroup(context.Background(), netdriver.SecurityGroupConfig{
		Name: name, Description: name, VPCID: vpcID,
	})
	if err != nil {
		t.Fatalf("CreateSecurityGroup: %v", err)
	}

	return sg.ID
}

func describeCluster(t *testing.T, client *awselasticache.Client, id string) *awselasticache.DescribeCacheClustersOutput {
	t.Helper()

	out, err := client.DescribeCacheClusters(context.Background(), &awselasticache.DescribeCacheClustersInput{
		CacheClusterId: aws.String(id),
	})
	if err != nil || len(out.CacheClusters) != 1 {
		t.Fatalf("DescribeCacheClusters %s = %+v, %v", id, out, err)
	}

	return out
}

func sgIDs(out *awselasticache.DescribeCacheClustersOutput) []string {
	var ids []string

	for _, sg := range out.CacheClusters[0].SecurityGroups {
		if aws.ToString(sg.Status) != "active" {
			return []string{"bad-status:" + aws.ToString(sg.Status)}
		}

		ids = append(ids, aws.ToString(sg.SecurityGroupId))
	}

	return ids
}

// TestSDKCacheClusterSettingsRoundTrip checks the security groups, snapshot
// retention, snapshot window and maintenance window of a cluster are echoed on
// create, describe and modify, as Terraform needs to plan clean after apply.
func TestSDKCacheClusterSettingsRoundTrip(t *testing.T) {
	client, cloud := newSDKClientAndCloud(t)
	ctx := context.Background()

	vpc := mustVPC(t, cloud)
	sgA, sgB := mustSecurityGroup(t, cloud, vpc, "a"), mustSecurityGroup(t, cloud, vpc, "b")

	if _, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("c1"), Engine: aws.String("redis"), CacheNodeType: aws.String("cache.t3.micro"),
		NumCacheNodes: aws.Int32(1), SecurityGroupIds: []string{sgA},
		SnapshotRetentionLimit: aws.Int32(5), SnapshotWindow: aws.String("03:00-04:00"),
		PreferredMaintenanceWindow: aws.String("Tue:02:00-Tue:03:00"),
	}); err != nil {
		t.Fatalf("CreateCacheCluster: %v", err)
	}

	out := describeCluster(t, client, "c1")
	c := out.CacheClusters[0]

	if got := sgIDs(out); !slices.Equal(got, []string{sgA}) {
		t.Errorf("SecurityGroups = %v, want [%s]", got, sgA)
	}

	if aws.ToInt32(c.SnapshotRetentionLimit) != 5 || aws.ToString(c.SnapshotWindow) != "03:00-04:00" ||
		aws.ToString(c.PreferredMaintenanceWindow) != "tue:02:00-tue:03:00" {
		t.Errorf("settings not echoed: retention=%v window=%v maint=%v",
			aws.ToInt32(c.SnapshotRetentionLimit), aws.ToString(c.SnapshotWindow), aws.ToString(c.PreferredMaintenanceWindow))
	}

	mod, err := client.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{
		CacheClusterId: aws.String("c1"), SecurityGroupIds: []string{sgA, sgB},
		SnapshotRetentionLimit: aws.Int32(0), SnapshotWindow: aws.String("06:00-07:00"),
		PreferredMaintenanceWindow: aws.String("sat:22:00-sun:00:00"),
	})
	if err != nil {
		t.Fatalf("ModifyCacheCluster: %v", err)
	}

	if aws.ToString(mod.CacheCluster.SnapshotWindow) != "06:00-07:00" {
		t.Errorf("modify response SnapshotWindow = %q", aws.ToString(mod.CacheCluster.SnapshotWindow))
	}

	out = describeCluster(t, client, "c1")
	c = out.CacheClusters[0]

	if got := sgIDs(out); !slices.Equal(got, []string{sgA, sgB}) {
		t.Errorf("SecurityGroups after modify = %v", got)
	}

	if aws.ToInt32(c.SnapshotRetentionLimit) != 0 || aws.ToString(c.SnapshotWindow) != "06:00-07:00" ||
		aws.ToString(c.PreferredMaintenanceWindow) != "sat:22:00-sun:00:00" {
		t.Errorf("settings after modify: retention=%v window=%v maint=%v",
			aws.ToInt32(c.SnapshotRetentionLimit), aws.ToString(c.SnapshotWindow), aws.ToString(c.PreferredMaintenanceWindow))
	}

	// A modify that names none of the settings leaves them alone.
	if _, err = client.ModifyCacheCluster(ctx, &awselasticache.ModifyCacheClusterInput{
		CacheClusterId: aws.String("c1"), AutoMinorVersionUpgrade: aws.Bool(false),
	}); err != nil {
		t.Fatalf("ModifyCacheCluster: %v", err)
	}

	out = describeCluster(t, client, "c1")
	if got := sgIDs(out); len(got) != 2 || aws.ToString(out.CacheClusters[0].SnapshotWindow) != "06:00-07:00" {
		t.Errorf("unrelated modify changed settings: %v %q", got, aws.ToString(out.CacheClusters[0].SnapshotWindow))
	}
}

// TestSDKCacheClusterSettingsDefaults checks a cluster created without the
// settings reports an assigned maintenance window and, for Redis, a snapshot
// window, and no security groups or retention.
func TestSDKCacheClusterSettingsDefaults(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	for _, engine := range []string{"redis", "memcached"} {
		id := "d-" + engine

		if _, err := client.CreateCacheCluster(ctx, &awselasticache.CreateCacheClusterInput{
			CacheClusterId: aws.String(id), Engine: aws.String(engine), CacheNodeType: aws.String("cache.t3.micro"),
			NumCacheNodes: aws.Int32(1),
		}); err != nil {
			t.Fatalf("CreateCacheCluster %s: %v", engine, err)
		}

		out := describeCluster(t, client, id)
		c := out.CacheClusters[0]

		if aws.ToString(c.PreferredMaintenanceWindow) == "" {
			t.Errorf("%s: no default maintenance window", engine)
		}

		if (aws.ToString(c.SnapshotWindow) != "") != (engine == "redis") {
			t.Errorf("%s: SnapshotWindow = %q", engine, aws.ToString(c.SnapshotWindow))
		}

		if aws.ToInt32(c.SnapshotRetentionLimit) != 0 || len(c.SecurityGroups) != 0 {
			t.Errorf("%s: retention=%d sgs=%v", engine, aws.ToInt32(c.SnapshotRetentionLimit), c.SecurityGroups)
		}
	}
}

// TestSDKCacheClusterSettingsValidation checks bad retention, windows, unknown
// security groups and Memcached backups are rejected on create and modify.
func TestSDKCacheClusterSettingsValidation(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	create := func(id, engine string, mut func(*awselasticache.CreateCacheClusterInput)) error {
		in := &awselasticache.CreateCacheClusterInput{
			CacheClusterId: aws.String(id), Engine: aws.String(engine), CacheNodeType: aws.String("cache.t3.micro"),
			NumCacheNodes: aws.Int32(1),
		}
		mut(in)

		_, err := client.CreateCacheCluster(ctx, in)

		return err
	}

	requireCode(t, create("v1", "redis", func(in *awselasticache.CreateCacheClusterInput) {
		in.SnapshotRetentionLimit = aws.Int32(36)
	}), "InvalidParameterValue")
	requireCode(t, create("v2", "redis", func(in *awselasticache.CreateCacheClusterInput) {
		in.SnapshotWindow = aws.String("3am-4am")
	}), "InvalidParameterValue")
	requireCode(t, create("v3", "redis", func(in *awselasticache.CreateCacheClusterInput) {
		in.PreferredMaintenanceWindow = aws.String("funday:02:00-funday:03:00")
	}), "InvalidParameterValue")
	requireCode(t, create("v4", "redis", func(in *awselasticache.CreateCacheClusterInput) {
		in.PreferredMaintenanceWindow = aws.String("mon:02:00-mon:02:30")
	}), "InvalidParameterValue")
	requireCode(t, create("v5", "redis", func(in *awselasticache.CreateCacheClusterInput) {
		in.SecurityGroupIds = []string{"sg-doesnotexist"}
	}), "InvalidParameterValue")
	requireCode(t, create("v6", "memcached", func(in *awselasticache.CreateCacheClusterInput) {
		in.SnapshotRetentionLimit = aws.Int32(3)
	}), "InvalidParameterCombination")

	// None of the rejected creates left a cluster behind.
	out, err := client.DescribeCacheClusters(ctx, &awselasticache.DescribeCacheClustersInput{})
	if err != nil || len(out.CacheClusters) != 0 {
		t.Fatalf("clusters after rejected creates = %+v, %v", out, err)
	}

	if err = create("ok", "redis", func(*awselasticache.CreateCacheClusterInput) {}); err != nil {
		t.Fatalf("create: %v", err)
	}

	for name, in := range map[string]*awselasticache.ModifyCacheClusterInput{
		"retention": {SnapshotRetentionLimit: aws.Int32(-1)},
		"window":    {SnapshotWindow: aws.String("25:00-26:00")},
		"maint":     {PreferredMaintenanceWindow: aws.String("mon:02:00")},
		"sg":        {SecurityGroupIds: []string{"sg-doesnotexist"}},
	} {
		in.CacheClusterId = aws.String("ok")

		if _, err = client.ModifyCacheCluster(ctx, in); err == nil {
			t.Errorf("modify %s: expected an error", name)
		}
	}

	out2 := describeCluster(t, client, "ok")
	if aws.ToInt32(out2.CacheClusters[0].SnapshotRetentionLimit) != 0 {
		t.Errorf("rejected modify changed retention")
	}
}

// TestSDKReplicationGroupMemberSnapshotSettings checks a replication group's
// member clusters report the group's snapshot settings, including after
// ModifyReplicationGroup, plus a maintenance window.
func TestSDKReplicationGroupMemberSnapshotSettings(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	if _, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), ReplicationGroupDescription: aws.String("x"),
		SnapshotRetentionLimit: aws.Int32(4), SnapshotWindow: aws.String("02:00-03:00"),
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	check := func(retention int32, window string) {
		t.Helper()

		c := describeCluster(t, client, "rg1-001").CacheClusters[0]
		if aws.ToInt32(c.SnapshotRetentionLimit) != retention || aws.ToString(c.SnapshotWindow) != window ||
			aws.ToString(c.PreferredMaintenanceWindow) == "" {
			t.Errorf("member settings = retention %d window %q maint %q",
				aws.ToInt32(c.SnapshotRetentionLimit), aws.ToString(c.SnapshotWindow), aws.ToString(c.PreferredMaintenanceWindow))
		}
	}

	check(4, "02:00-03:00")

	if _, err := client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg1"), SnapshotRetentionLimit: aws.Int32(9), SnapshotWindow: aws.String("08:00-09:00"),
	}); err != nil {
		t.Fatalf("ModifyReplicationGroup: %v", err)
	}

	check(9, "08:00-09:00")
}
