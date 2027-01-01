package ec2_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	ec2provider "github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	vpcprovider "github.com/stackshy/cloudemu/v2/providers/aws/vpc"
	ec2server "github.com/stackshy/cloudemu/v2/server/aws/ec2"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// refusalFixture builds a handler over one resource of each kind and returns a
// replacer that puts their ids in place of {name}.
func refusalFixture(t *testing.T) (*ec2server.Handler, *strings.Replacer) {
	t.Helper()

	must := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	opts := config.NewOptions()
	compute, network := ec2provider.New(opts), vpcprovider.New(opts)
	network.SetInstanceResolver(compute) // as the AWS factory wires them
	ctx := t.Context()

	vpc, err := network.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	must(err)
	sg, err := network.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{Name: "g", Description: "g", VPCID: vpc.ID})
	must(err)
	must(network.AddIngressRule(ctx, sg.ID, netdriver.SecurityRule{Protocol: "tcp", FromPort: 22, ToPort: 22, CIDR: "10.0.0.0/8", RuleID: "sgr-in"}))
	rt, err := network.CreateRouteTable(ctx, netdriver.RouteTableConfig{VPCID: vpc.ID})
	must(err)
	pl, err := network.CreateManagedPrefixList(ctx, netdriver.PrefixListConfig{Name: "p", AddressFamily: "IPv4", MaxEntries: 5})
	must(err)
	instances, err := compute.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t2.micro"}, 1)
	must(err)
	_, err = compute.CreateLaunchTemplate(ctx, computedriver.LaunchTemplateConfig{Name: "lt"})
	must(err)

	return ec2server.New(compute, network, "123456789012"),
		strings.NewReplacer("{vpc}", vpc.ID, "{sg}", sg.ID, "{rtb}", rt.ID, "{pl}", pl.ID, "{i}", instances[0].ID)
}

var refusalText = regexp.MustCompile(`(?s)<Code>(.*?)</Code>.*?<Message>(.*?)</Message>`)

// TestRefusals pins the answer to requests that break a rule, and which rule
// answers when a request breaks several.
func TestRefusals(t *testing.T) {
	h, ids := refusalFixture(t)

	const (
		ingress       = "Action=AuthorizeSecurityGroupIngress&GroupId={sg}&IpPermissions.1.IpProtocol=tcp&IpPermissions.1.FromPort=22&IpPermissions.1.ToPort=22"
		modify        = "Action=ModifySecurityGroupRules&GroupId={sg}&SecurityGroupRule.1.SecurityGroupRuleId="
		badFilter     = "InvalidParameterValue: The filter 'x' is invalid"
		oneTarget     = "InvalidParameterValue: exactly one of CidrIpv4, CidrIpv6, PrefixListId or ReferencedGroupId must be specified"
		noRouteTarget = "InvalidParameterValue: one of GatewayId / NatGatewayId / VpcPeeringConnectionId is required"

		perm = "&IpPermissions.1.IpProtocol=tcp&IpPermissions.1.FromPort=1&IpPermissions.1.ToPort=1&IpPermissions.1.IpRanges.1.CidrIp=10.0.0.0/8"
	)

	for _, tc := range []struct{ form, want string }{
		{"Action=AssociateAddress&AllocationId=gone&InstanceId=gone&NetworkInterfaceId=gone",
			"InvalidParameterCombination: You may specify an instance ID or a network interface ID, but not both"},
		{"Action=AssociateAddress&AllocationId=gone&InstanceId=gone", "InvalidInstanceID.NotFound: instance gone not found"},
		{"Action=AssociateAddress&AllocationId=gone&InstanceId={i}", `InvalidAllocationID.NotFound: elastic IP "gone" not found`},
		{"Action=AttachNetworkInterface&NetworkInterfaceId=gone&InstanceId=gone",
			"InvalidInstanceID.NotFound: instance gone not found"},
		{"Action=AttachNetworkInterface&NetworkInterfaceId=gone&InstanceId={i}",
			`InvalidNetworkInterfaceID.NotFound: network interface "gone" not found`},
		{"Action=CreateNetworkInterface", "InvalidParameterValue: SubnetId is required"},
		{"Action=CreateAutoScalingGroup&AutoScalingGroupName=a&MinSize=5&MaxSize=1",
			"ValidationError: Valid requests must contain either a LaunchTemplate, LaunchConfigurationName, InstanceId or MixedInstancesPolicy parameter."},
		{"Action=CreateAutoScalingGroup&AutoScalingGroupName=a&MinSize=5&MaxSize=1&LaunchConfigurationName=l",
			"InvalidParameterValue: max size must be >= min size"},
		{"Action=DescribeInstanceTypes&InstanceType.1=t2.micro&InstanceType.2=x9.huge",
			"InvalidInstanceType: The instance type 'x9.huge' is not supported"},
		{"Action=RunInstances&MinCount=0&MaxCount=0&LaunchTemplate.LaunchTemplateName=gone",
			"InvalidParameterValue: Invalid value '0' for parameter minCount is invalid. minCount must be greater than 0"},
		{"Action=RunInstances&MinCount=2&MaxCount=1&LaunchTemplate.LaunchTemplateName=gone",
			"InvalidParameterValue: Invalid value '1' for parameter maxCount is invalid. maxCount must be greater than or equal to minCount 2"},
		{"Action=RunInstances&LaunchTemplate.LaunchTemplateName=gone",
			`InvalidLaunchTemplateId.NotFound: template "gone" not found`},
		{"Action=RunInstances&LaunchTemplate.LaunchTemplateName=lt&LaunchTemplate.Version=7",
			`InvalidLaunchTemplateId.NotFound: launch template version "7" not found`},
		{"Action=DescribeInstanceAttribute&InstanceId=gone&Attribute=groupSet",
			`InvalidInstanceID.NotFound: instance "gone" not found`},
		{"Action=DescribeManagedPrefixLists&PrefixListId.1=pl-gone&Filter.1.Name=x", badFilter},
		{"Action=DescribeManagedPrefixLists&PrefixListId.1={pl}&PrefixListId.2=pl-gone",
			"InvalidPrefixListID.NotFound: The prefix list ID 'pl-gone' does not exist"},
		{"Action=ModifyManagedPrefixList&PrefixListId=pl-gone&CurrentVersion=x",
			"InvalidParameterValue: CurrentVersion must be an integer"},
		{"Action=ModifyManagedPrefixList&PrefixListId=pl-gone&CurrentVersion=9",
			`InvalidPrefixListID.NotFound: managed prefix list "pl-gone" not found`},
		{"Action=ModifyManagedPrefixList&PrefixListId={pl}&CurrentVersion=9",
			`IncorrectState: prefix list "{pl}" has version 1, not the requested 9`},
		{"Action=CreateRoute&RouteTableId=gone&DestinationCidrBlock=0.0.0.0/0", noRouteTarget},
		{"Action=ReplaceRoute&RouteTableId=gone&DestinationCidrBlock=0.0.0.0/0", noRouteTarget},
		{"Action=ReplaceRoute&RouteTableId=gone&DestinationCidrBlock=0.0.0.0/0&GatewayId=igw-gone",
			"InvalidRouteTableID.NotFound: The route table ID 'gone' does not exist"},
		{"Action=ReplaceRoute&RouteTableId={rtb}&DestinationCidrBlock=0.0.0.0/0&GatewayId=igw-gone",
			`InvalidRoute.NotFound: route "0.0.0.0/0" not found in route table "{rtb}"`},
		{"Action=ReplaceRoute&RouteTableId={rtb}&DestinationCidrBlock=10.0.0.0/16&GatewayId=igw-gone",
			`InvalidInternetGatewayID.NotFound: InvalidInternetGatewayID.NotFound: internet gateway "igw-gone" does not exist`},
		{ingress + "&IpPermissions.1.IpRanges.1.CidrIp=10.0.0.0/8",
			"InvalidPermission.Duplicate: the specified rule already exists"},
		{ingress + "&IpPermissions.1.IpRanges.1.CidrIp=10.0.0.0/8&IpPermissions.1.IpRanges.2.CidrIp=192.168.0.0/16",
			"InvalidPermission.Duplicate: the specified rule already exists"},
		{strings.Replace(ingress, "{sg}", "sg-gone", 1) + "&IpPermissions.1.IpRanges.1.CidrIp=10.0.0.0/8",
			`InvalidGroup.NotFound: security group "sg-gone" not found`},
		{"Action=RevokeSecurityGroupIngress&GroupId=sg-gone&SecurityGroupRuleId.1=sgr-in",
			`InvalidGroup.NotFound: security group "sg-gone" not found`},
		{"Action=RevokeSecurityGroupIngress&GroupId={sg}&SecurityGroupRuleId.1=sgr-gone",
			`InvalidSecurityGroupRuleId.NotFound: security group rule "sgr-gone" not found`},
		{"Action=RevokeSecurityGroupEgress&GroupId={sg}&SecurityGroupRuleId.1=sgr-in",
			`InvalidSecurityGroupRuleId.NotFound: security group rule "sgr-in" not found`},
		{"Action=RevokeSecurityGroupIngress&GroupId={sg}", "InvalidParameterValue: at least one IpPermissions rule is required"},
		{modify + "sgr-gone", oneTarget},
		{modify + "sgr-gone&SecurityGroupRule.1.SecurityGroupRule.CidrIpv4=10.0.0.0/8&SecurityGroupRule.1.SecurityGroupRule.CidrIpv6=::/0" +
			"&SecurityGroupRule.2.SecurityGroupRule.CidrIpv4=10.0.0.0/8", oneTarget},
		{modify + "sgr-gone&SecurityGroupRule.1.SecurityGroupRule.IpProtocol=-1&SecurityGroupRule.1.SecurityGroupRule.CidrIpv4=10.0.0.0/8",
			`InvalidSecurityGroupRuleId.NotFound: security group rule "sgr-gone" not found`},
		{strings.Replace(modify, "{sg}", "sg-gone", 1) + "sgr-in&SecurityGroupRule.1.SecurityGroupRule.IpProtocol=-1" +
			"&SecurityGroupRule.1.SecurityGroupRule.CidrIpv4=10.0.0.0/8",
			`InvalidGroup.NotFound: security group "sg-gone" not found`},
		{"Action=UpdateSecurityGroupRuleDescriptionsIngress&GroupId=sg-gone" + perm,
			`InvalidGroup.NotFound: security group "sg-gone" not found`},
		{"Action=UpdateSecurityGroupRuleDescriptionsIngress&GroupId={sg}" + perm,
			"InvalidSecurityGroupRuleId.NotFound: the specified security group rule does not exist"},
		{"Action=CreateTags&ResourceId.1=vpc-gone&Tag.1.Key=aws:x&Tag.1.Value=v",
			"InvalidTagKey.Malformed: The specified tag key is not valid. Tag keys cannot be empty or null, and cannot start with aws:"},
		{"Action=CreateTags&ResourceId.1=vpc-gone&Tag.1.Key=" + strings.Repeat("k", 129),
			"InvalidParameterValue: Tag key exceeds the maximum length of 128 characters"},
		{"Action=CreateTags&ResourceId.1=vpc-gone&Tag.1.Key=k&Tag.1.Value=" + strings.Repeat("v", 257),
			"InvalidParameterValue: Tag value exceeds the maximum length of 256 characters"},
		{"Action=CreateTags&ResourceId.1=vpc-gone&Tag.1.Key=k&Tag.1.Value=v",
			`InvalidID.NotFound: resource "vpc-gone" not found`},
		{"Action=DescribeVpcAttribute&VpcId=vpc-gone", `InvalidVpcID.NotFound: vpc "vpc-gone" not found`},
		{"Action=DescribeVpcAttribute&VpcId={vpc}", "MissingParameter: The request must contain the parameter Attribute"},
		{"Action=DescribeVpcAttribute&VpcId={vpc}&Attribute=x", "InvalidParameterValue: Invalid value for VPC attribute"},
		{"Action=DescribeVpcs&VpcId.1=vpc-gone&Filter.1.Name=x", `InvalidVpcID.NotFound: vpc "vpc-gone" not found`},
		{"Action=DescribeVpcs&Filter.1.Name=x&Filter.1.Value.1=y", badFilter},
		{"Action=DescribeSubnets&Filter.1.Name=x", badFilter},
		{"Action=DescribeInternetGateways&Filter.1.Name=x", badFilter},
		{"Action=DescribeNatGateways&Filter.1.Name=x", badFilter},
		{"Action=DescribeNetworkAcls&Filter.1.Name=x", badFilter},
		{"Action=DescribeRouteTables&RouteTableId.1=rtb-gone&Filter.1.Name=x",
			`InvalidRouteTableID.NotFound: route table "rtb-gone" not found`},
		{"Action=DescribeRouteTables&Filter.1.Name=x", badFilter},
		{"Action=DescribeAddresses&Filter.1.Name=x", badFilter},
		{"Action=DescribeDhcpOptions&Filter.1.Name=x", badFilter},
		{"Action=DescribeVpcPeeringConnections&Filter.1.Name=x", badFilter},
		{"Action=DescribePrefixLists&Filter.1.Name=x", badFilter},
		{"Action=DescribeNetworkInterfaces&NetworkInterfaceId.1=eni-gone&Filter.1.Name=attachment.x",
			"InvalidParameterValue: The filter 'attachment.x' is invalid"},
		{"Action=DescribeSecurityGroups&GroupId.1=sg-gone&Filter.1.Name=x", badFilter},
		{"Action=DescribeSecurityGroupRules&Filter.1.Name=vpc-id", "InvalidParameterValue: The filter 'vpc-id' is invalid"},
		{"Action=DescribeVolumes&VolumeId.1=vol-gone&Filter.1.Name=x", badFilter},
		{"Action=DescribeSnapshots&SnapshotId.1=snap-gone&Filter.1.Name=x", badFilter},
		{"Action=DescribeImages&ImageId.1=ami-gone&Filter.1.Name=x", badFilter},
	} {
		form, err := url.ParseQuery(ids.Replace(tc.form))
		if err != nil {
			t.Fatal(err)
		}

		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		got := w.Body.String()
		if m := refusalText.FindStringSubmatch(got); m != nil {
			got = html.UnescapeString(m[1] + ": " + m[2])
		}

		if want := ids.Replace(tc.want); w.Code != http.StatusBadRequest || got != want {
			t.Errorf("%s\n= %d %s\nwant 400 %s", tc.form, w.Code, got, want)
		}
	}
}
