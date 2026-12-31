package ec2_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func TestAuthorizeSecurityGroupCIDRValidation(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name     string
		ipv4     string
		ipv6     string
		wantCode string
	}{
		{name: "valid IPv4", ipv4: "10.1.0.0/16"},
		{name: "valid IPv4 maximum prefix", ipv4: "10.1.0.1/32"},
		{name: "valid IPv6", ipv6: "2001:db8::/32"},
		{name: "valid IPv6 maximum prefix", ipv6: "2001:db8::1/128"},
		{name: "invalid IPv4 address and prefix", ipv4: "300.0.0.0/99", wantCode: "InvalidParameterValue"},
		{name: "IPv4 prefix length out of range", ipv4: "10.1.0.0/33", wantCode: "InvalidParameterValue"},
		{name: "IPv6 prefix length out of range", ipv6: "2001:db8::/129", wantCode: "InvalidParameterValue"},
		{name: "malformed IPv4", ipv4: "banana", wantCode: "InvalidParameterValue"},
		{name: "IPv6 in IPv4 field", ipv4: "2001:db8::/32", wantCode: "InvalidParameterValue"},
		{name: "IPv4 in IPv6 field", ipv6: "10.1.0.0/16", wantCode: "InvalidParameterValue"},
		{name: "malformed IPv6", ipv6: "banana", wantCode: "InvalidParameterValue"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newSGServer(t)
			groupID := newPortTestGroup(t, ctx, c)
			perm := ec2types.IpPermission{
				IpProtocol: aws.String("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
			}
			if tt.ipv4 != "" {
				perm.IpRanges = []ec2types.IpRange{{CidrIp: aws.String(tt.ipv4)}}
			}
			if tt.ipv6 != "" {
				perm.Ipv6Ranges = []ec2types.Ipv6Range{{CidrIpv6: aws.String(tt.ipv6)}}
			}

			_, err := c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
				GroupId: aws.String(groupID), IpPermissions: []ec2types.IpPermission{perm},
			})
			assertSGErrCode(t, "ingress", err, tt.wantCode)

			_, err = c.AuthorizeSecurityGroupEgress(ctx, &ec2.AuthorizeSecurityGroupEgressInput{
				GroupId: aws.String(groupID), IpPermissions: []ec2types.IpPermission{perm},
			})
			assertSGErrCode(t, "egress", err, tt.wantCode)
		})
	}
}

func TestModifySecurityGroupRulesCIDRValidation(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name     string
		ipv4     string
		ipv6     string
		wantCode string
	}{
		{name: "valid IPv4", ipv4: "10.1.0.0/16"},
		{name: "valid IPv4 maximum prefix", ipv4: "10.1.0.1/32"},
		{name: "valid IPv6", ipv6: "2001:db8::/32"},
		{name: "valid IPv6 maximum prefix", ipv6: "2001:db8::1/128"},
		{name: "invalid IPv4 address and prefix", ipv4: "300.0.0.0/99", wantCode: "InvalidParameterValue"},
		{name: "IPv4 prefix length out of range", ipv4: "10.1.0.0/33", wantCode: "InvalidParameterValue"},
		{name: "IPv6 prefix length out of range", ipv6: "2001:db8::/129", wantCode: "InvalidParameterValue"},
		{name: "malformed IPv4", ipv4: "banana", wantCode: "InvalidParameterValue"},
		{name: "malformed IPv6", ipv6: "banana", wantCode: "InvalidParameterValue"},
		{name: "IPv4 in IPv6 field", ipv6: "10.1.0.0/16", wantCode: "InvalidParameterValue"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newSGServer(t)
			groupID, ruleID := authorizeIngressRuleID(t, ctx, c)
			request := &ec2types.SecurityGroupRuleRequest{
				IpProtocol: aws.String("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
			}
			if tt.ipv4 != "" {
				request.CidrIpv4 = aws.String(tt.ipv4)
			}
			if tt.ipv6 != "" {
				request.CidrIpv6 = aws.String(tt.ipv6)
			}

			_, err := c.ModifySecurityGroupRules(ctx, &ec2.ModifySecurityGroupRulesInput{
				GroupId: aws.String(groupID),
				SecurityGroupRules: []ec2types.SecurityGroupRuleUpdate{{
					SecurityGroupRuleId: aws.String(ruleID),
					SecurityGroupRule:   request,
				}},
			})
			assertSGErrCode(t, "modify", err, tt.wantCode)

			if tt.wantCode != "" {
				if got := describeSGRuleByID(t, ctx, c, ruleID); aws.ToString(got.CidrIpv4) != "0.0.0.0/0" {
					t.Fatalf("rejected modify changed the rule: %+v", got)
				}
			}
		})
	}
}
