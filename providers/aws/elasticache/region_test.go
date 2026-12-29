package elasticache_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestRegionFromOptions: a provider is one region, so the region in an ARN is
// the one it was built with and never the one on the context of the call.
func TestRegionFromOptions(t *testing.T) {
	m := elasticache.New(config.NewOptions(config.WithRegion("eu-west-1")))
	ctx := scope.WithRegion(t.Context(), "ap-south-1")

	out, err := m.CreateCache(ctx, driver.CacheConfig{Name: "r"})
	if err != nil {
		t.Fatal(err)
	}

	user, err := m.CreateUser(ctx, &driver.UserConfig{
		ID: "u", Name: "u", Engine: "redis", AccessString: "on ~* +@all", NoPasswordNeeded: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	group, err := m.CreateUserGroup(ctx, driver.UserGroupConfig{ID: "g", Engine: "redis", UserIDs: []string{"default"}})
	if err != nil {
		t.Fatal(err)
	}

	described, err := m.DescribeUsers(ctx, "u", "")
	if err != nil {
		t.Fatal(err)
	}

	for _, arn := range []string{out.ARN, user.ARN, group.ARN, described[0].ARN} {
		if !strings.Contains(arn, ":eu-west-1:") {
			t.Errorf("ARN = %s, want it in eu-west-1", arn)
		}
	}
}
