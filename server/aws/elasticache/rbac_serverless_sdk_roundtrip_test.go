package elasticache_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselasticache "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sdkPassword = "abcdefghijklmnop12"

func sdkUser(t *testing.T, client *awselasticache.Client, id, name string) {
	t.Helper()

	_, err := client.CreateUser(context.Background(), &awselasticache.CreateUserInput{
		UserId: aws.String(id), UserName: aws.String(name), Engine: aws.String("redis"),
		AccessString: aws.String("on ~* +@all"), NoPasswordRequired: aws.Bool(true),
	})
	require.NoError(t, err)
}

func TestSDKUsers(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	out, err := client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("Alice"), UserName: aws.String("alice"), Engine: aws.String("redis"),
		AccessString: aws.String("on ~* +@read"), Passwords: []string{sdkPassword},
		Tags: []ectypes.Tag{{Key: aws.String("k"), Value: aws.String("v")}},
	})
	require.NoError(t, err)
	assert.Equal(t, "alice", aws.ToString(out.UserId))
	assert.Equal(t, "active", aws.ToString(out.Status))
	assert.Equal(t, ectypes.AuthenticationTypePassword, out.Authentication.Type)
	assert.EqualValues(t, 1, aws.ToInt32(out.Authentication.PasswordCount))
	assert.Equal(t, "6.0", aws.ToString(out.MinimumEngineVersion))

	tags, err := client.ListTagsForResource(ctx, &awselasticache.ListTagsForResourceInput{ResourceName: out.ARN})
	require.NoError(t, err)
	require.Len(t, tags.TagList, 1)

	// AuthenticationMode form.
	iam, err := client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("iamuser"), UserName: aws.String("iamuser"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@all"),
		AuthenticationMode: &ectypes.AuthenticationMode{Type: ectypes.InputAuthenticationTypeIam},
	})
	require.NoError(t, err)
	assert.Equal(t, ectypes.AuthenticationTypeIam, iam.Authentication.Type)

	_, err = client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("pwmode"), UserName: aws.String("pw"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@all"),
		AuthenticationMode: &ectypes.AuthenticationMode{Type: ectypes.InputAuthenticationTypePassword, Passwords: []string{sdkPassword}},
	})
	require.NoError(t, err)

	nop, err := client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("nopw"), UserName: aws.String("nopw"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@all"),
		AuthenticationMode: &ectypes.AuthenticationMode{Type: ectypes.InputAuthenticationTypeNoPassword},
	})
	require.NoError(t, err)
	assert.EqualValues(t, "no-password-required", nop.Authentication.Type, "echoes the requested mode, as the Terraform provider expects")

	_, err = client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("iamx"), UserName: aws.String("different"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@all"),
		AuthenticationMode: &ectypes.AuthenticationMode{Type: ectypes.InputAuthenticationTypeIam},
	})
	requireCode(t, err, "InvalidParameterCombination")

	_, err = client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("badmode"), UserName: aws.String("bad"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@all"),
		AuthenticationMode: &ectypes.AuthenticationMode{Type: "bogus"},
	})
	requireCode(t, err, "InvalidParameterValue")

	modNP, err := client.ModifyUser(ctx, &awselasticache.ModifyUserInput{
		UserId: aws.String("pwmode"), AuthenticationMode: &ectypes.AuthenticationMode{Type: ectypes.InputAuthenticationTypeNoPassword},
	})
	require.NoError(t, err)
	assert.EqualValues(t, "no-password-required", modNP.Authentication.Type)

	mod, err := client.ModifyUser(ctx, &awselasticache.ModifyUserInput{
		UserId: aws.String("alice"), AppendAccessString: aws.String("+set"),
	})
	require.NoError(t, err)
	assert.Equal(t, "on ~* +@read +set", aws.ToString(mod.AccessString))

	one, err := client.DescribeUsers(ctx, &awselasticache.DescribeUsersInput{UserId: aws.String("alice")})
	require.NoError(t, err)
	require.Len(t, one.Users, 1)

	list, err := client.DescribeUsers(ctx, &awselasticache.DescribeUsersInput{MaxRecords: aws.Int32(2)})
	require.NoError(t, err)
	assert.Len(t, list.Users, 2)
	require.NotNil(t, list.Marker)

	rest, err := client.DescribeUsers(ctx, &awselasticache.DescribeUsersInput{Marker: list.Marker})
	require.NoError(t, err)
	assert.Len(t, rest.Users, 3) // default + 4 users - 2 (iamx, badmode rejected)

	_, err = client.DescribeUsers(ctx, &awselasticache.DescribeUsersInput{UserId: aws.String("ghost")})
	requireCode(t, err, "UserNotFound")

	_, err = client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("alice"), UserName: aws.String("alice"), Engine: aws.String("redis"),
		AccessString: aws.String("on ~* +@read"), NoPasswordRequired: aws.Bool(true),
	})
	requireCode(t, err, "UserAlreadyExists")

	_, err = client.CreateUser(ctx, &awselasticache.CreateUserInput{
		UserId: aws.String("x"), UserName: aws.String("x"), Engine: aws.String("redis"), AccessString: aws.String("on ~* +@read"),
	})
	requireCode(t, err, "InvalidParameterCombination")

	_, err = client.ModifyUser(ctx, &awselasticache.ModifyUserInput{UserId: aws.String("ghost"), AccessString: aws.String("on")})
	requireCode(t, err, "UserNotFound")

	_, err = client.DeleteUser(ctx, &awselasticache.DeleteUserInput{UserId: aws.String("default")})
	requireCode(t, err, "InvalidParameterValue")

	del, err := client.DeleteUser(ctx, &awselasticache.DeleteUserInput{UserId: aws.String("alice")})
	require.NoError(t, err)
	assert.Equal(t, "deleting", aws.ToString(del.Status))

	_, err = client.DeleteUser(ctx, &awselasticache.DeleteUserInput{UserId: aws.String("alice")})
	requireCode(t, err, "UserNotFound")
}

func TestSDKUserGroups(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	sdkUser(t, client, "dflt", "default")
	sdkUser(t, client, "app", "app")

	_, err := client.CreateUserGroup(ctx, &awselasticache.CreateUserGroupInput{
		UserGroupId: aws.String("g"), Engine: aws.String("redis"), UserIds: []string{"app"},
	})
	requireCode(t, err, "DefaultUserRequired")

	g, err := client.CreateUserGroup(ctx, &awselasticache.CreateUserGroupInput{
		UserGroupId: aws.String("g"), Engine: aws.String("redis"), UserIds: []string{"dflt"},
	})
	require.NoError(t, err)
	assert.Equal(t, "active", aws.ToString(g.Status))
	assert.Equal(t, []string{"dflt"}, g.UserIds)

	_, err = client.CreateUserGroup(ctx, &awselasticache.CreateUserGroupInput{
		UserGroupId: aws.String("g"), Engine: aws.String("redis"), UserIds: []string{"dflt"},
	})
	requireCode(t, err, "UserGroupAlreadyExists")

	mg, err := client.ModifyUserGroup(ctx, &awselasticache.ModifyUserGroupInput{UserGroupId: aws.String("g"), UserIdsToAdd: []string{"app"}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"dflt", "app"}, mg.UserIds)

	_, err = client.ModifyUserGroup(ctx, &awselasticache.ModifyUserGroupInput{UserGroupId: aws.String("g"), UserIdsToRemove: []string{"dflt"}})
	requireCode(t, err, "DefaultUserRequired")

	_, err = client.ModifyUserGroup(ctx, &awselasticache.ModifyUserGroupInput{UserGroupId: aws.String("none"), UserIdsToAdd: []string{"app"}})
	requireCode(t, err, "UserGroupNotFound")

	u, err := client.DescribeUsers(ctx, &awselasticache.DescribeUsersInput{UserId: aws.String("app")})
	require.NoError(t, err)
	assert.Equal(t, []string{"g"}, u.Users[0].UserGroupIds)

	// Replication group association.
	_, err = client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg"), ReplicationGroupDescription: aws.String("d"), UserGroupIds: []string{"g"},
	})
	requireCode(t, err, "InvalidParameterCombination")

	rg, err := client.CreateReplicationGroup(ctx, &awselasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("rg"), ReplicationGroupDescription: aws.String("d"),
		UserGroupIds: []string{"g"}, TransitEncryptionEnabled: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"g"}, rg.ReplicationGroup.UserGroupIds)

	d, err := client.DescribeUserGroups(ctx, &awselasticache.DescribeUserGroupsInput{UserGroupId: aws.String("g")})
	require.NoError(t, err)
	assert.Equal(t, []string{"rg"}, d.UserGroups[0].ReplicationGroups)

	_, err = client.DeleteUserGroup(ctx, &awselasticache.DeleteUserGroupInput{UserGroupId: aws.String("g")})
	requireCode(t, err, "InvalidUserGroupState")

	mod, err := client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg"), UserGroupIdsToRemove: []string{"g"},
	})
	require.NoError(t, err)
	assert.Empty(t, mod.ReplicationGroup.UserGroupIds)

	_, err = client.ModifyReplicationGroup(ctx, &awselasticache.ModifyReplicationGroupInput{
		ReplicationGroupId: aws.String("rg"), UserGroupIdsToAdd: []string{"missing"},
	})
	requireCode(t, err, "UserGroupNotFound")

	del, err := client.DeleteUserGroup(ctx, &awselasticache.DeleteUserGroupInput{UserGroupId: aws.String("g")})
	require.NoError(t, err)
	assert.Equal(t, "deleting", aws.ToString(del.Status))

	all, err := client.DescribeUserGroups(ctx, &awselasticache.DescribeUserGroupsInput{})
	require.NoError(t, err)
	assert.Empty(t, all.UserGroups)

	_, err = client.DescribeUserGroups(ctx, &awselasticache.DescribeUserGroupsInput{UserGroupId: aws.String("g")})
	requireCode(t, err, "UserGroupNotFound")
}

func TestSDKServerless(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	out, err := client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{
		ServerlessCacheName: aws.String("sc1"), Engine: aws.String("redis"), Description: aws.String("d"),
		SubnetIds: []string{"subnet-a", "subnet-b"}, SecurityGroupIds: []string{},
		CacheUsageLimits: &ectypes.CacheUsageLimits{
			DataStorage:   &ectypes.DataStorage{Maximum: aws.Int32(10), Unit: ectypes.DataStorageUnitGb},
			ECPUPerSecond: &ectypes.ECPUPerSecond{Maximum: aws.Int32(5000)},
		},
		SnapshotRetentionLimit: aws.Int32(3), DailySnapshotTime: aws.String("04:00"),
		Tags: []ectypes.Tag{{Key: aws.String("a"), Value: aws.String("b")}},
	})
	require.NoError(t, err)

	sc := out.ServerlessCache
	assert.Equal(t, "sc1", aws.ToString(sc.ServerlessCacheName))
	assert.Equal(t, "available", aws.ToString(sc.Status))
	assert.Equal(t, "7", aws.ToString(sc.MajorEngineVersion))
	assert.Equal(t, []string{"subnet-a", "subnet-b"}, sc.SubnetIds)
	assert.EqualValues(t, 10, aws.ToInt32(sc.CacheUsageLimits.DataStorage.Maximum))
	assert.Equal(t, ectypes.DataStorageUnitGb, sc.CacheUsageLimits.DataStorage.Unit)
	assert.EqualValues(t, 5000, aws.ToInt32(sc.CacheUsageLimits.ECPUPerSecond.Maximum))
	assert.EqualValues(t, 6380, aws.ToInt32(sc.ReaderEndpoint.Port))
	assert.EqualValues(t, 3, aws.ToInt32(sc.SnapshotRetentionLimit))
	assert.Equal(t, "04:00", aws.ToString(sc.DailySnapshotTime))

	tags, err := client.ListTagsForResource(ctx, &awselasticache.ListTagsForResourceInput{ResourceName: sc.ARN})
	require.NoError(t, err)
	require.Len(t, tags.TagList, 1)

	mod, err := client.ModifyServerlessCache(ctx, &awselasticache.ModifyServerlessCacheInput{
		ServerlessCacheName: aws.String("sc1"), Description: aws.String("e"),
		CacheUsageLimits: &ectypes.CacheUsageLimits{ECPUPerSecond: &ectypes.ECPUPerSecond{Maximum: aws.Int32(9000), Minimum: aws.Int32(2000)}},
	})
	require.NoError(t, err)
	assert.Equal(t, "e", aws.ToString(mod.ServerlessCache.Description))
	assert.EqualValues(t, 9000, aws.ToInt32(mod.ServerlessCache.CacheUsageLimits.ECPUPerSecond.Maximum))
	assert.EqualValues(t, 10, aws.ToInt32(mod.ServerlessCache.CacheUsageLimits.DataStorage.Maximum))

	d, err := client.DescribeServerlessCaches(ctx, &awselasticache.DescribeServerlessCachesInput{ServerlessCacheName: aws.String("sc1")})
	require.NoError(t, err)
	require.Len(t, d.ServerlessCaches, 1)

	// Errors.
	_, err = client.ModifyServerlessCache(ctx, &awselasticache.ModifyServerlessCacheInput{
		ServerlessCacheName: aws.String("sc1"), SecurityGroupIds: []string{"sg-missing"},
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{ServerlessCacheName: aws.String("sc1"), Engine: aws.String("redis")})
	requireCode(t, err, "ServerlessCacheAlreadyExistsFault")

	_, err = client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{ServerlessCacheName: aws.String("z"), Engine: aws.String("oracle")})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{
		ServerlessCacheName: aws.String("z"), Engine: aws.String("redis"),
		CacheUsageLimits: &ectypes.CacheUsageLimits{DataStorage: &ectypes.DataStorage{Maximum: aws.Int32(10), Unit: "TB"}},
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{
		ServerlessCacheName: aws.String("z"), Engine: aws.String("redis"), UserGroupId: aws.String("ghost"),
	})
	requireCode(t, err, "UserGroupNotFound")

	_, err = client.ModifyServerlessCache(ctx, &awselasticache.ModifyServerlessCacheInput{ServerlessCacheName: aws.String("ghost")})
	requireCode(t, err, "ServerlessCacheNotFoundFault")

	_, err = client.DescribeServerlessCaches(ctx, &awselasticache.DescribeServerlessCachesInput{ServerlessCacheName: aws.String("ghost")})
	requireCode(t, err, "ServerlessCacheNotFoundFault")

	_, err = client.DescribeServerlessCaches(ctx, &awselasticache.DescribeServerlessCachesInput{MaxResults: aws.Int32(500)})
	requireCode(t, err, "InvalidParameterValue")

	del, err := client.DeleteServerlessCache(ctx, &awselasticache.DeleteServerlessCacheInput{
		ServerlessCacheName: aws.String("sc1"), FinalSnapshotName: aws.String("fin"),
	})
	require.NoError(t, err)
	assert.Equal(t, "deleting", aws.ToString(del.ServerlessCache.Status))

	snaps, err := client.DescribeServerlessCacheSnapshots(ctx, &awselasticache.DescribeServerlessCacheSnapshotsInput{})
	require.NoError(t, err)
	require.Len(t, snaps.ServerlessCacheSnapshots, 1)
	assert.Equal(t, "fin", aws.ToString(snaps.ServerlessCacheSnapshots[0].ServerlessCacheSnapshotName))
}

func TestSDKServerlessSnapshots(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	_, err := client.CreateServerlessCache(ctx, &awselasticache.CreateServerlessCacheInput{ServerlessCacheName: aws.String("sc"), Engine: aws.String("valkey")})
	require.NoError(t, err)

	snap, err := client.CreateServerlessCacheSnapshot(ctx, &awselasticache.CreateServerlessCacheSnapshotInput{
		ServerlessCacheName: aws.String("sc"), ServerlessCacheSnapshotName: aws.String("s1"),
	})
	require.NoError(t, err)

	s := snap.ServerlessCacheSnapshot
	assert.Equal(t, "available", aws.ToString(s.Status))
	assert.Equal(t, "manual", aws.ToString(s.SnapshotType))
	assert.Equal(t, "sc", aws.ToString(s.ServerlessCacheConfiguration.ServerlessCacheName))
	assert.Equal(t, "valkey", aws.ToString(s.ServerlessCacheConfiguration.Engine))

	cp, err := client.CopyServerlessCacheSnapshot(ctx, &awselasticache.CopyServerlessCacheSnapshotInput{
		SourceServerlessCacheSnapshotName: aws.String("s1"), TargetServerlessCacheSnapshotName: aws.String("s2"),
	})
	require.NoError(t, err)
	assert.Equal(t, "s2", aws.ToString(cp.ServerlessCacheSnapshot.ServerlessCacheSnapshotName))

	ex, err := client.ExportServerlessCacheSnapshot(ctx, &awselasticache.ExportServerlessCacheSnapshotInput{
		ServerlessCacheSnapshotName: aws.String("s1"), S3BucketName: aws.String("bkt"),
	})
	require.NoError(t, err)
	assert.Equal(t, "exporting", aws.ToString(ex.ServerlessCacheSnapshot.Status))

	byCache, err := client.DescribeServerlessCacheSnapshots(ctx, &awselasticache.DescribeServerlessCacheSnapshotsInput{
		ServerlessCacheName: aws.String("sc"), MaxResults: aws.Int32(1),
	})
	require.NoError(t, err)
	assert.Len(t, byCache.ServerlessCacheSnapshots, 1)
	require.NotNil(t, byCache.NextToken)

	next, err := client.DescribeServerlessCacheSnapshots(ctx, &awselasticache.DescribeServerlessCacheSnapshotsInput{
		ServerlessCacheName: aws.String("sc"), NextToken: byCache.NextToken,
	})
	require.NoError(t, err)
	assert.Len(t, next.ServerlessCacheSnapshots, 1)
	assert.Nil(t, next.NextToken)

	_, err = client.CreateServerlessCacheSnapshot(ctx, &awselasticache.CreateServerlessCacheSnapshotInput{
		ServerlessCacheName: aws.String("sc"), ServerlessCacheSnapshotName: aws.String("s1"),
	})
	requireCode(t, err, "ServerlessCacheSnapshotAlreadyExistsFault")

	_, err = client.CreateServerlessCacheSnapshot(ctx, &awselasticache.CreateServerlessCacheSnapshotInput{
		ServerlessCacheName: aws.String("ghost"), ServerlessCacheSnapshotName: aws.String("s9"),
	})
	requireCode(t, err, "ServerlessCacheNotFoundFault")

	_, err = client.CopyServerlessCacheSnapshot(ctx, &awselasticache.CopyServerlessCacheSnapshotInput{
		SourceServerlessCacheSnapshotName: aws.String("ghost"), TargetServerlessCacheSnapshotName: aws.String("t"),
	})
	requireCode(t, err, "ServerlessCacheSnapshotNotFoundFault")

	_, err = client.ExportServerlessCacheSnapshot(ctx, &awselasticache.ExportServerlessCacheSnapshotInput{
		ServerlessCacheSnapshotName: aws.String("s1"), S3BucketName: aws.String(""),
	})
	requireCode(t, err, "InvalidParameterValue")

	_, err = client.DescribeServerlessCacheSnapshots(ctx, &awselasticache.DescribeServerlessCacheSnapshotsInput{
		ServerlessCacheSnapshotName: aws.String("ghost"),
	})
	requireCode(t, err, "ServerlessCacheSnapshotNotFoundFault")

	del, err := client.DeleteServerlessCacheSnapshot(ctx, &awselasticache.DeleteServerlessCacheSnapshotInput{ServerlessCacheSnapshotName: aws.String("s2")})
	require.NoError(t, err)
	assert.Equal(t, "deleting", aws.ToString(del.ServerlessCacheSnapshot.Status))

	_, err = client.DeleteServerlessCacheSnapshot(ctx, &awselasticache.DeleteServerlessCacheSnapshotInput{ServerlessCacheSnapshotName: aws.String("s2")})
	requireCode(t, err, "ServerlessCacheSnapshotNotFoundFault")
}

func TestSDKUnknownAuthenticationMode(t *testing.T) {
	client := newSDKClient(t)
	mode := &ectypes.AuthenticationMode{Type: "magic"}

	_, err := client.CreateUser(context.Background(), &awselasticache.CreateUserInput{
		UserId: aws.String("u1"), UserName: aws.String("u1"), Engine: aws.String("redis"),
		AccessString: aws.String("on ~* +@all"), AuthenticationMode: mode,
	})

	var invalid *ectypes.InvalidParameterValueException
	require.ErrorAs(t, err, &invalid)

	_, err = client.ModifyUser(context.Background(), &awselasticache.ModifyUserInput{
		UserId: aws.String("default"), AuthenticationMode: mode,
	})
	require.ErrorAs(t, err, &invalid)
}
