package elbv2_test

import (
	"context"
	"errors"
	"fmt"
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
	gwlb := createIPTypeLB(t, client, "ip-err-gw", elbtypes.LoadBalancerTypeEnumGateway, "")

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
		{"gwlb without public ipv4", gwlb, elbtypes.IpAddressTypeDualstackWithoutPublicIpv4, "InvalidConfigurationRequest"},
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

func TestSDKInternalLoadBalancerIpAddressTypes(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	for _, typ := range []elbtypes.LoadBalancerTypeEnum{
		elbtypes.LoadBalancerTypeEnumApplication, elbtypes.LoadBalancerTypeEnumNetwork,
	} {
		arn := createIPTypeLB(t, client, "ip-int-"+string(typ), typ, elbtypes.LoadBalancerSchemeEnumInternal)

		if _, err := client.SetIpAddressType(ctx, &elb.SetIpAddressTypeInput{
			LoadBalancerArn: arn, IpAddressType: elbtypes.IpAddressTypeDualstack,
		}); err != nil {
			t.Errorf("internal %s dualstack: %v", typ, err)
		}
	}
}

func TestSDKCreateLoadBalancerIpAddressTypeValidation(t *testing.T) {
	client := newSDKClient(t)

	cases := []struct {
		name   string
		typ    elbtypes.LoadBalancerTypeEnum
		scheme elbtypes.LoadBalancerSchemeEnum
		ip     elbtypes.IpAddressType
		code   string
	}{
		{"internal alb dualstack", elbtypes.LoadBalancerTypeEnumApplication, elbtypes.LoadBalancerSchemeEnumInternal,
			elbtypes.IpAddressTypeDualstack, ""},
		{"internal nlb dualstack", elbtypes.LoadBalancerTypeEnumNetwork, elbtypes.LoadBalancerSchemeEnumInternal,
			elbtypes.IpAddressTypeDualstack, ""},
		{"alb no public ipv4", elbtypes.LoadBalancerTypeEnumApplication, elbtypes.LoadBalancerSchemeEnumInternetFacing,
			elbtypes.IpAddressTypeDualstackWithoutPublicIpv4, ""},
		{"gwlb dualstack", elbtypes.LoadBalancerTypeEnumGateway, "", elbtypes.IpAddressTypeDualstack, ""},
		{"nlb no public ipv4", elbtypes.LoadBalancerTypeEnumNetwork, elbtypes.LoadBalancerSchemeEnumInternetFacing,
			elbtypes.IpAddressTypeDualstackWithoutPublicIpv4, "InvalidConfigurationRequest"},
		{"gwlb no public ipv4", elbtypes.LoadBalancerTypeEnumGateway, "",
			elbtypes.IpAddressTypeDualstackWithoutPublicIpv4, "InvalidConfigurationRequest"},
		{"bogus", elbtypes.LoadBalancerTypeEnumApplication, "", "bogus", "ValidationError"},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.CreateLoadBalancer(context.Background(), &elb.CreateLoadBalancerInput{
				Name:          aws.String(fmt.Sprintf("ip-create-%d", i)),
				Type:          tc.typ,
				Scheme:        tc.scheme,
				IpAddressType: tc.ip,
				Subnets:       []string{"subnet-a", "subnet-b"},
			})
			if tc.code == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}

			requireAPICode(t, err, tc.code)
		})
	}
}
