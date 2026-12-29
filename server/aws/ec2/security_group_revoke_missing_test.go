package ec2_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// TestRevokeMissingSecurityGroupRule: outside the default VPC EC2 refuses to
// revoke a rule the group does not have and removes none of the others. In the
// default VPC it returns the unknown rules.
func TestRevokeMissingSecurityGroupRule(t *testing.T) {
	ctx := t.Context()
	c := newSGServer(t)

	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	if err != nil {
		t.Fatalf("DescribeVpcs: %v", err)
	}

	defaultID := ""

	for i := range vpcs.Vpcs {
		if aws.ToBool(vpcs.Vpcs[i].IsDefault) {
			defaultID = aws.ToString(vpcs.Vpcs[i].VpcId)
		}
	}

	rule := func(port int32) ec2types.IpPermission {
		return ec2types.IpPermission{
			IpProtocol: aws.String("tcp"), FromPort: aws.Int32(port), ToPort: aws.Int32(port),
			IpRanges: []ec2types.IpRange{{CidrIp: aws.String("10.0.0.0/8")}},
		}
	}

	for name, tc := range map[string]struct {
		vpcID, code   string
		unknown, left int
	}{
		"own VPC":     {createSGTestVPC(t, ctx, c, "10.0.0.0/16"), "InvalidPermission.NotFound", 0, 1},
		"default VPC": {defaultID, "", 1, 0},
	} {
		sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
			GroupName: aws.String("revoke"), Description: aws.String("d"), VpcId: aws.String(tc.vpcID),
		})
		if err != nil {
			t.Fatalf("%s: CreateSecurityGroup: %v", name, err)
		}

		if _, err = c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
			GroupId: sg.GroupId, IpPermissions: []ec2types.IpPermission{rule(22)},
		}); err != nil {
			t.Fatalf("%s: AuthorizeSecurityGroupIngress: %v", name, err)
		}

		out, err := c.RevokeSecurityGroupIngress(ctx, &ec2.RevokeSecurityGroupIngressInput{
			GroupId: sg.GroupId, IpPermissions: []ec2types.IpPermission{rule(22), rule(443)},
		})
		assertSGErrCode(t, name+": revoke ingress", err, tc.code)

		if err == nil && (!aws.ToBool(out.Return) || len(out.UnknownIpPermissions) != tc.unknown) {
			t.Errorf("%s: Return %v, unknown %v, want %d unknown", name, aws.ToBool(out.Return), out.UnknownIpPermissions, tc.unknown)
		}

		after, err := c.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{GroupIds: []string{aws.ToString(sg.GroupId)}})
		if err != nil {
			t.Fatalf("%s: DescribeSecurityGroups: %v", name, err)
		}

		if got := len(after.SecurityGroups[0].IpPermissions); got != tc.left {
			t.Errorf("%s: %d rules left, want %d", name, got, tc.left)
		}

		_, err = c.RevokeSecurityGroupEgress(ctx, &ec2.RevokeSecurityGroupEgressInput{
			GroupId: sg.GroupId, IpPermissions: []ec2types.IpPermission{rule(443)},
		})
		assertSGErrCode(t, name+": revoke egress", err, tc.code)
	}
}
