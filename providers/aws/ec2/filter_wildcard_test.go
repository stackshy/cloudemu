package ec2

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestDescribeInstancesFilterWildcards: * and ? in a filter value match as on EC2.
func TestDescribeInstancesFilterWildcards(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := defaultConfig()
	cfg.InstanceType = "t3.micro"
	cfg.Tags = map[string]string{"Name": "web-1"}

	_, err := m.RunInstances(ctx, cfg, 1)
	requireNoError(t, err)

	for _, tc := range []struct {
		name, value string
		want        int
	}{
		{"instance-type", "t3.*", 1},
		{"instance-type", "t?.micro", 1},
		{"instance-type", "m5.*", 0},
		{"instance-lifecycle", "*", 0},
		{"tag:Name", "web-*", 1},
		{"tag-key", "Na*", 1},
	} {
		got, err := m.DescribeInstances(ctx, nil, []driver.DescribeFilter{{Name: tc.name, Values: []string{tc.value}}})
		requireNoError(t, err)

		if len(got) != tc.want {
			t.Errorf("%s=%s found %d instances, want %d", tc.name, tc.value, len(got), tc.want)
		}
	}
}
