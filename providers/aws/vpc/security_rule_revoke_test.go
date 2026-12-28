package vpc

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestRevokeSecurityGroupRules: a rule the group does not have fails the whole
// call, except in the default VPC, where it is returned.
func TestRevokeSecurityGroupRules(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	own, err := m.CreateVPC(ctx, driver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	requireNoError(t, err)

	vpcs, err := m.DescribeVPCs(ctx, nil)
	requireNoError(t, err)

	defaultID := ""

	for i := range vpcs {
		if vpcs[i].IsDefault {
			defaultID = vpcs[i].ID
		}
	}

	ssh := driver.SecurityRule{Protocol: "tcp", FromPort: 22, ToPort: 22, CIDR: "10.0.0.0/8"}
	web := driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "10.0.0.0/8"}

	for name, tc := range map[string]struct {
		vpcID         string
		reason        string
		unknown, left int
	}{
		"own VPC":     {own.ID, "InvalidPermission.NotFound", 0, 1},
		"default VPC": {defaultID, "", 1, 0},
	} {
		sg, err := m.CreateSecurityGroup(ctx, driver.SecurityGroupConfig{Name: "revoke", Description: "d", VPCID: tc.vpcID})
		requireNoError(t, err)
		requireNoError(t, m.AddIngressRule(ctx, sg.ID, ssh))

		unknown, err := m.RevokeSecurityGroupRules(ctx, sg.ID, false, []driver.SecurityRule{ssh, web})
		if got := cerrors.ReasonOf(err); got != tc.reason || len(unknown) != tc.unknown {
			t.Errorf("%s: unknown %v, err %v, want %d unknown and reason %q", name, unknown, err, tc.unknown, tc.reason)
		}

		after, err := m.DescribeSecurityGroups(ctx, []string{sg.ID})
		requireNoError(t, err)

		if got := len(after[0].IngressRules); got != tc.left {
			t.Errorf("%s: %d rules left, want %d", name, got, tc.left)
		}

		// The ports of an all-traffic rule do not count.
		_, err = m.RevokeSecurityGroupRules(ctx, sg.ID, true,
			[]driver.SecurityRule{{Protocol: "-1", FromPort: -1, ToPort: -1, CIDR: "0.0.0.0/0"}})
		requireNoError(t, err)
	}

	_, err = m.RevokeSecurityGroupRules(ctx, "sg-none", false, []driver.SecurityRule{ssh})
	if !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != "" {
		t.Errorf("missing group: %v, want a plain NotFound", err)
	}
}
