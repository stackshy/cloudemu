package kms_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/kms"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestRegionFromOptions: a provider is one region, so the region in an ARN is
// the one it was built with and never the one on the context of the call.
func TestRegionFromOptions(t *testing.T) {
	m := kms.New(config.NewOptions(config.WithRegion("eu-west-1")))
	ctx := scope.WithRegion(t.Context(), "ap-south-1")

	out, err := m.CreateKey(ctx, driver.CreateKeyInput{})
	if err != nil {
		t.Fatal(err)
	}

	if arn := out.ARN; !strings.Contains(arn, ":eu-west-1:") {
		t.Errorf("ARN = %s, want it in eu-west-1", arn)
	}
}
