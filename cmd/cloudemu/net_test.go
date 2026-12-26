//go:build unix

package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestCLINet holds the `cloudemu net` rows.
func TestCLINet(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "CL10", Leg: servetest.LegAWS, Run: cliNet},
	})
}

// cliNet is CL10: two EC2 instances in one subnet whose security group
// allows TCP 22 from the VPC; `cloudemu net can-connect` says YES on 22 and
// NO on a port the group does not open.
func cliNet(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	a, b, err := twoEC2Instances(ctx, inst)
	if err != nil {
		return err
	}

	for port, want := range map[string]string{"22": "YES", "3306": "NO"} {
		out, err := cloudemuVerb(ctx, inst, "net", "can-connect", a, b, "--port", port, "--protocol", "tcp")
		if err != nil {
			return err
		}

		if !strings.HasPrefix(out, want+":") {
			return fmt.Errorf("%w: can-connect on port %s = %q, want %s", errUnexpected, port, out, want)
		}
	}

	return nil
}

// twoEC2Instances creates a VPC, a subnet, a security group that allows TCP
// 22 from the VPC, and two instances in them.
func twoEC2Instances(ctx context.Context, inst *servetest.Instance) (string, string, error) {
	c := ec2.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.90.0.0/16")})
	if err != nil {
		return "", "", fmt.Errorf("CreateVpc: %w", err)
	}

	subnet, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{VpcId: vpc.Vpc.VpcId, CidrBlock: aws.String("10.90.1.0/24")})
	if err != nil {
		return "", "", fmt.Errorf("CreateSubnet: %w", err)
	}

	sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("cl10"), Description: aws.String("cl10"), VpcId: vpc.Vpc.VpcId,
	})
	if err != nil {
		return "", "", fmt.Errorf("CreateSecurityGroup: %w", err)
	}

	if _, err := c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: sg.GroupId,
		IpPermissions: []ec2types.IpPermission{{
			IpProtocol: aws.String("tcp"), FromPort: aws.Int32(22), ToPort: aws.Int32(22),
			IpRanges: []ec2types.IpRange{{CidrIp: aws.String("10.90.0.0/16")}},
		}},
	}); err != nil {
		return "", "", fmt.Errorf("AuthorizeSecurityGroupIngress: %w", err)
	}

	run, err := c.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(2), MaxCount: aws.Int32(2),
		SubnetId: subnet.Subnet.SubnetId, SecurityGroupIds: []string{aws.ToString(sg.GroupId)},
	})
	if err != nil {
		return "", "", fmt.Errorf("RunInstances: %w", err)
	}

	if len(run.Instances) != 2 {
		return "", "", fmt.Errorf("%w: RunInstances started %d instances", errUnexpected, len(run.Instances))
	}

	return aws.ToString(run.Instances[0].InstanceId), aws.ToString(run.Instances[1].InstanceId), nil
}
