package vpc

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestSecurityGroupRuleCIDRValidation(t *testing.T) {
	tests := []struct {
		name    string
		rule    driver.SecurityRule
		wantErr bool
	}{
		{
			name: "valid IPv4",
			rule: driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "10.1.0.0/16"},
		},
		{
			name: "valid IPv4 maximum prefix",
			rule: driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "10.1.0.1/32"},
		},
		{
			name: "valid IPv6",
			rule: driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, IPv6CIDR: "2001:db8::/32"},
		},
		{
			name: "valid IPv6 maximum prefix",
			rule: driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, IPv6CIDR: "2001:db8::1/128"},
		},
		{
			name:    "malformed IPv4",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "banana"},
			wantErr: true,
		},
		{
			name:    "invalid IPv4 address and prefix",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "300.0.0.0/99"},
			wantErr: true,
		},
		{
			name:    "IPv4 prefix length out of range",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "10.1.0.0/33"},
			wantErr: true,
		},
		{
			name:    "IPv6 prefix length out of range",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, IPv6CIDR: "2001:db8::/129"},
			wantErr: true,
		},
		{
			name:    "IPv6 range in IPv4 field",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, CIDR: "2001:db8::/32"},
			wantErr: true,
		},
		{
			name:    "IPv4 range in IPv6 field",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, IPv6CIDR: "10.1.0.0/16"},
			wantErr: true,
		},
		{
			name:    "malformed IPv6",
			rule:    driver.SecurityRule{Protocol: "tcp", FromPort: 443, ToPort: 443, IPv6CIDR: "banana"},
			wantErr: true,
		},
		{
			name: "referenced group has no CIDR",
			rule: driver.SecurityRule{
				Protocol: "tcp", FromPort: 443, ToPort: 443, ReferencedGroupID: "sg-other",
			},
		},
		{
			name: "prefix list has no CIDR",
			rule: driver.SecurityRule{
				Protocol: "tcp", FromPort: 443, ToPort: 443, PrefixListID: "pl-12345678",
			},
		},
	}

	for _, egress := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				m := newTestMock()
				v := createTestVPC(m)

				sg, err := m.CreateSecurityGroup(context.Background(),
					driver.SecurityGroupConfig{Name: "sg", Description: "sg", VPCID: v.ID})
				requireNoError(t, err)

				add := m.AddIngressRule
				if egress {
					add = m.AddEgressRule
				}

				err = add(context.Background(), sg.ID, tt.rule)
				switch {
				case tt.wantErr && !cerrors.IsInvalidArgument(err):
					t.Fatalf("egress=%v err = %v, want InvalidArgument", egress, err)
				case !tt.wantErr && err != nil:
					t.Fatalf("egress=%v unexpected error: %v", egress, err)
				}
			})
		}
	}
}

func TestModifySecurityGroupRuleRejectsBadCIDR(t *testing.T) {
	m := newTestMock()
	groupID := sgWithRules(t, m)

	err := m.ModifySecurityGroupRule(context.Background(), groupID, "sgr-ingress", driver.SecurityRule{
		Protocol: "tcp", FromPort: 22, ToPort: 22, CIDR: "300.0.0.0/99",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("err = %v, want InvalidArgument", err)
	}

	if got := ruleByID(t, m, groupID, "sgr-ingress"); got.CIDR != "0.0.0.0/0" {
		t.Fatalf("rejected modify changed the rule: %+v", got)
	}
}
