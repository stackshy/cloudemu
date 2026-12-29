package sfn_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// TestRegionFromOptions: a provider is one region, so the region in an ARN is
// the one it was built with and never the one on the context of the call.
func TestRegionFromOptions(t *testing.T) {
	m := sfn.New(config.NewOptions(config.WithRegion("eu-west-1")))
	ctx := scope.WithRegion(t.Context(), "ap-south-1")

	arn, _, _, err := m.CreateStateMachine(ctx, driver.CreateStateMachineInput{
		Name: "r", RoleArn: "arn:aws:iam::123456789012:role/r",
		Definition: `{"StartAt":"A","States":{"A":{"Type":"Pass","End":true}}}`,
	})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(arn, ":eu-west-1:") {
		t.Errorf("ARN = %s, want it in eu-west-1", arn)
	}
}
