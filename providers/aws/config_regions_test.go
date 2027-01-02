package aws

import (
	"context"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	configdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestConfigRecordsIAMOnlyInOlderRegions(t *testing.T) {
	for region, want := range map[string]bool{"us-east-1": true, "eu-west-1": true, "ap-south-2": false, "mx-central-1": false} {
		p := New(config.WithRegion(region))
		if _, err := p.IAM.CreateUser(context.Background(), iamdriver.UserConfig{Name: "u"}); err != nil {
			t.Fatal(err)
		}

		items, err := configInventory{p}.list(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		isUser := func(i configdriver.ConfigurationItem) bool { return i.ResourceType == cfgUser }
		if got := slices.ContainsFunc(items, isUser); got != want {
			t.Errorf("%s: IAM user recorded %v, want %v", region, got, want)
		}
	}
}
