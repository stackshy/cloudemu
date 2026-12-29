package redis_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/redis/go-redis/v9"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	redisengine "github.com/stackshy/cloudemu/v2/contrib/realengine/redis"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	firstToken  = "first-token-1234567"
	secondToken = "second-token-123456"
)

// checkRedisPassword expects only want to be let in. An empty want means that
// no password is asked for.
func checkRedisPassword(t *testing.T, addr, want string) {
	t.Helper()

	for _, password := range []string{"", firstToken, secondToken} {
		if want == "" && password != "" {
			continue
		}

		rdb := redis.NewClient(&redis.Options{Addr: addr, Password: password, MaxRetries: -1})
		err := rdb.Set(t.Context(), "k", "v", 0).Err()
		_ = rdb.Close()

		switch {
		case password == want && err != nil:
			t.Errorf("password %q: %v", password, err)
		case password != want && (err == nil || !strings.Contains(err.Error(), "NOAUTH") && !strings.Contains(err.Error(), "WRONGPASS")):
			t.Errorf("password %q: error %v, want a refusal", password, err)
		}
	}
}

// TestRedisAuthToken: a cache with a token lets nobody in without it, on a
// server for this machine and on one open to other hosts.
func TestRedisAuthToken(t *testing.T) {
	for _, host := range []string{"", "0.0.0.0"} {
		t.Run("host="+host, func(t *testing.T) {
			eng := redisengine.NewOn(host)
			t.Cleanup(func() { _ = eng.Close() })

			// Provisioning a running cache again changes its token.
			for _, token := range []string{firstToken, secondToken, ""} {
				res, err := eng.Provision(t.Context(), config.CacheProvisionRequest{CacheID: "c1", Engine: "redis", AuthToken: token})
				if err != nil {
					t.Fatalf("Provision: %v", err)
				}

				checkRedisPassword(t, fmt.Sprintf("%s:%d", res.Host, res.Port), token)
			}
		})
	}
}

// TestElastiCacheAuthToken follows the token of a replication group through
// create, a change, a restore of the saved state and a delete.
func TestElastiCacheAuthToken(t *testing.T) {
	eng := redisengine.New()
	t.Cleanup(func() { _ = eng.Close() })

	cloud := cloudemu.NewAWS(config.WithCacheEngine(eng))
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(t.Context(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatal(err)
	}

	client := elasticache.NewFromConfig(cfg, func(o *elasticache.Options) { o.BaseEndpoint = aws.String(ts.URL) })
	ctx := t.Context()

	if _, err := client.CreateReplicationGroup(ctx, &elasticache.CreateReplicationGroupInput{
		ReplicationGroupId: aws.String("app"), ReplicationGroupDescription: aws.String("app"), Engine: aws.String("redis"),
		CacheNodeType: aws.String("cache.t3.micro"), TransitEncryptionEnabled: aws.Bool(true), AuthToken: aws.String(firstToken),
	}); err != nil {
		t.Fatalf("CreateReplicationGroup: %v", err)
	}

	group := func() (string, bool) {
		out, err := client.DescribeReplicationGroups(ctx, &elasticache.DescribeReplicationGroupsInput{ReplicationGroupId: aws.String("app")})
		if err != nil {
			t.Fatalf("DescribeReplicationGroups: %v", err)
		}

		ep := out.ReplicationGroups[0].NodeGroups[0].PrimaryEndpoint

		return fmt.Sprintf("%s:%d", aws.ToString(ep.Address), aws.ToInt32(ep.Port)), aws.ToBool(out.ReplicationGroups[0].AuthTokenEnabled)
	}

	addr, _ := group()
	checkRedisPassword(t, addr, firstToken)

	modify := func(in elasticache.ModifyReplicationGroupInput) {
		t.Helper()

		in.ReplicationGroupId = aws.String("app")
		if _, err := client.ModifyReplicationGroup(ctx, &in); err != nil {
			t.Fatalf("ModifyReplicationGroup: %v", err)
		}
	}

	modify(elasticache.ModifyReplicationGroupInput{AuthToken: aws.String(secondToken)})
	checkRedisPassword(t, addr, secondToken)

	// A restarted engine is empty and gets the token from the saved state.
	if err := eng.ResetEngine(ctx); err != nil {
		t.Fatal(err)
	}

	if err := cloud.ElastiCache.ReconcileEngines(ctx); err != nil {
		t.Fatalf("ReconcileEngines: %v", err)
	}

	addr, _ = group()
	checkRedisPassword(t, addr, secondToken)

	modify(elasticache.ModifyReplicationGroupInput{AuthTokenUpdateStrategy: ectypes.AuthTokenUpdateStrategyTypeDelete})
	checkRedisPassword(t, addr, "")

	if _, enabled := group(); enabled {
		t.Error("AuthTokenEnabled is still true after DELETE")
	}

	if _, err := client.CreateCacheCluster(ctx, &elasticache.CreateCacheClusterInput{
		CacheClusterId: aws.String("single"), Engine: aws.String("redis"), CacheNodeType: aws.String("cache.t3.micro"),
		NumCacheNodes: aws.Int32(1), AuthToken: aws.String(firstToken),
	}); err != nil {
		t.Fatalf("CreateCacheCluster: %v", err)
	}

	info, err := cloud.ElastiCache.GetCache(ctx, "single")
	if err != nil {
		t.Fatal(err)
	}

	checkRedisPassword(t, info.Endpoint, firstToken)
}

// TestMemorystoreAuth: the Redis behind an instance asks for its AUTH string
// for as long as AUTH is on.
func TestMemorystoreAuth(t *testing.T) {
	eng := redisengine.New()
	t.Cleanup(func() { _ = eng.Close() })

	store := cloudemu.NewGCP(config.WithCacheEngine(eng)).Memorystore
	on, off := true, false

	info, err := store.CreateCache(t.Context(), cachedriver.CacheConfig{Name: "app", Engine: "redis", AuthEnabled: &on})
	if err != nil {
		t.Fatalf("CreateCache: %v", err)
	}

	addr := info.Endpoint

	ping := func(password string) error {
		rdb := redis.NewClient(&redis.Options{Addr: addr, Password: password, MaxRetries: -1})
		defer rdb.Close()

		return rdb.Ping(context.Background()).Err()
	}

	auth, err := store.AuthString(t.Context(), "app")
	if err != nil {
		t.Fatal(err)
	}

	if err := ping(auth); err != nil {
		t.Errorf("with the AUTH string: %v", err)
	}

	if err := ping(""); err == nil {
		t.Error("let in without the AUTH string")
	}

	if _, err := store.UpdateCache(t.Context(), cachedriver.CacheConfig{Name: "app", AuthEnabled: &off}); err != nil {
		t.Fatalf("UpdateCache: %v", err)
	}

	if err := ping(""); err != nil {
		t.Errorf("AUTH is off: %v", err)
	}
}
