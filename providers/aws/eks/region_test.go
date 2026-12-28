package eks_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/eks"
	"github.com/stackshy/cloudemu/v2/providers/aws/eks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestRegionFromOptions: a provider is one region, so the region in an ARN is
// the one it was built with and never the one on the context of the call.
func TestRegionFromOptions(t *testing.T) {
	m := eks.New(config.NewOptions(config.WithRegion("eu-west-1")))
	ctx := scope.WithRegion(t.Context(), "ap-south-1")

	out, err := m.CreateCluster(ctx, driver.ClusterConfig{
		Name: "r", Version: "1.32", RoleArn: "arn:aws:iam::123456789012:role/r",
		VPCConfig: driver.VPCConfig{SubnetIDs: []string{"subnet-1", "subnet-2"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if arn := out.ARN; !strings.Contains(arn, ":eu-west-1:") {
		t.Errorf("ARN = %s, want it in eu-west-1", arn)
	}
}
