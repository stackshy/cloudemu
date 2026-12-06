package elbv2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/smithy-go"
)

func createIPTypeLB(t *testing.T, client *elb.Client, name string, typ elbtypes.LoadBalancerTypeEnum,
	scheme elbtypes.LoadBalancerSchemeEnum) *string {
	t.Helper()

	out, err := client.CreateLoadBalancer(context.Background(), &elb.CreateLoadBalancerInput{
		Name:    aws.String(name),
		Type:    typ,
		Scheme:  scheme,
		Subnets: []string{"subnet-a", "subnet-b"},
	})
	if err != nil {
		t.Fatalf("CreateLoadBalancer(%s): %v", name, err)
	}

	return out.LoadBalancers[0].LoadBalancerArn
}

func requireAPICode(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestSDKSetIpAddressType(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	arn := createIPTypeLB(t, client, "ip-alb", elbtypes.LoadBalancerTypeEnumApplication,
		elbtypes.LoadBalancerSchemeEnumInternetFacing)

	for _, want := range []elbtypes.IpAddressType{
		elbtypes.IpAddressTypeDualstack,
		elbtypes.IpAddressTypeDualstackWithoutPublicIpv4,
		elbtypes.IpAddressTypeIpv4,
	} {
		out, err := client.SetIpAddressType(ctx, &elb.SetIpAddressTypeInput{LoadBalancerArn: arn, IpAddressType: want})
		if err != nil {
			t.Fatalf("SetIpAddressType(%s): %v", want, err)
		}

		if out.IpAddressType != want {
			t.Errorf("response IpAddressType = %q, want %q", out.IpAddressType, want)
		}

		d, err := client.DescribeLoadBalancers(ctx, &elb.DescribeLoadBalancersInput{LoadBalancerArns: []string{*arn}})
		if err != nil {
			t.Fatalf("DescribeLoadBalancers: %v", err)
		}

		if got := d.LoadBalancers[0].IpAddressType; got != want {
			t.Errorf("described IpAddressType = %q, want %q", got, want)
		}
	}
}

func TestSDKSetIpAddressTypeErrors(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	alb := createIPTypeLB(t, client, "ip-err-alb", elbtypes.LoadBalancerTypeEnumApplication,
		elbtypes.LoadBalancerSchemeEnumInternetFacing)
	nlb := createIPTypeLB(t, client, "ip-err-nlb", elbtypes.LoadBalancerTypeEnumNetwork,
		elbtypes.LoadBalancerSchemeEnumInternetFacing)
	internal := createIPTypeLB(t, client, "ip-err-int", elbtypes.LoadBalancerTypeEnumApplication,
		elbtypes.LoadBalancerSchemeEnumInternal)

	cases := []struct {
		name string
		arn  *string
		val  elbtypes.IpAddressType
		code string
	}{
		{"unknown lb", aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/nope/0123456789abcdef"),
			elbtypes.IpAddressTypeDualstack, "LoadBalancerNotFound"},
		{"bogus value", alb, "bogus", "ValidationError"},
		{"nlb without public ipv4", nlb, elbtypes.IpAddressTypeDualstackWithoutPublicIpv4, "InvalidConfigurationRequest"},
		{"internal dualstack", internal, elbtypes.IpAddressTypeDualstack, "InvalidConfigurationRequest"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.SetIpAddressType(ctx, &elb.SetIpAddressTypeInput{LoadBalancerArn: tc.arn, IpAddressType: tc.val})
			requireAPICode(t, err, tc.code)
		})
	}

	if _, err := client.SetIpAddressType(ctx, &elb.SetIpAddressTypeInput{
		LoadBalancerArn: nlb, IpAddressType: elbtypes.IpAddressTypeDualstack,
	}); err != nil {
		t.Fatalf("NLB dualstack: %v", err)
	}
}

func TestSDKCreateLoadBalancerIpAddressTypeValidation(t *testing.T) {
	client := newSDKClient(t)

	_, err := client.CreateLoadBalancer(context.Background(), &elb.CreateLoadBalancerInput{
		Name:          aws.String("ip-create-int"),
		Scheme:        elbtypes.LoadBalancerSchemeEnumInternal,
		IpAddressType: elbtypes.IpAddressTypeDualstack,
		Subnets:       []string{"subnet-a", "subnet-b"},
	})
	requireAPICode(t, err, "InvalidConfigurationRequest")
}
