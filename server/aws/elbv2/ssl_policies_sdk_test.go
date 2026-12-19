package elbv2_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/smithy-go"
)

func TestSDKDescribeSSLPolicies(t *testing.T) {
	client := newELBClient(t)
	ctx := context.Background()

	out, err := client.DescribeSSLPolicies(ctx, &elb.DescribeSSLPoliciesInput{
		Names: []string{"ELBSecurityPolicy-TLS13-1-2-2021-06"},
	})
	if err != nil {
		t.Fatalf("DescribeSSLPolicies: %v", err)
	}

	if len(out.SslPolicies) != 1 {
		t.Fatalf("got %d policies, want 1", len(out.SslPolicies))
	}

	p := out.SslPolicies[0]
	if aws.ToString(p.Name) != "ELBSecurityPolicy-TLS13-1-2-2021-06" || len(p.SslProtocols) != 2 ||
		len(p.Ciphers) != 11 || aws.ToInt32(p.Ciphers[0].Priority) != 1 || len(p.SupportedLoadBalancerTypes) != 2 {
		t.Fatalf("policy = %+v", p)
	}

	nlb, err := client.DescribeSSLPolicies(ctx, &elb.DescribeSSLPoliciesInput{
		LoadBalancerType: elbtypes.LoadBalancerTypeEnumNetwork, PageSize: aws.Int32(5),
	})
	if err != nil {
		t.Fatalf("DescribeSSLPolicies network: %v", err)
	}

	if len(nlb.SslPolicies) != 5 || nlb.NextMarker == nil {
		t.Fatalf("page 1: %d policies, marker %v; want 5 and a marker", len(nlb.SslPolicies), nlb.NextMarker)
	}

	_, err = client.DescribeSSLPolicies(ctx, &elb.DescribeSSLPoliciesInput{Names: []string{"nope"}})

	var nf *elbtypes.SSLPolicyNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("unknown policy: err = %v, want SSLPolicyNotFound", err)
	}
}

func TestSDKDescribeAccountLimits(t *testing.T) {
	client := newELBClient(t)

	out, err := client.DescribeAccountLimits(context.Background(), &elb.DescribeAccountLimitsInput{})
	if err != nil {
		t.Fatalf("DescribeAccountLimits: %v", err)
	}

	got := map[string]string{}
	for _, l := range out.Limits {
		got[aws.ToString(l.Name)] = aws.ToString(l.Max)
	}

	if got["application-load-balancers"] != "50" || got["target-groups"] != "3000" {
		t.Fatalf("limits = %v", got)
	}
}

func TestSDKRegisterTargetsInvalidTarget(t *testing.T) {
	client := newELBClient(t)
	ctx := context.Background()

	tg, err := client.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name: aws.String("tg"), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80), VpcId: aws.String("vpc-1"),
	})
	if err != nil {
		t.Fatalf("CreateTargetGroup: %v", err)
	}

	tgARN := tg.TargetGroups[0].TargetGroupArn

	_, err = client.RegisterTargets(ctx, &elb.RegisterTargetsInput{
		TargetGroupArn: tgARN, Targets: []elbtypes.TargetDescription{{Id: aws.String("i-0123456789abcdef0")}},
	})

	var invalid *elbtypes.InvalidTargetException
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want InvalidTargetException", err)
	}

	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidTarget" ||
		!strings.Contains(apiErr.ErrorMessage(), "i-0123456789abcdef0") {
		t.Fatalf("api error = %v, want code InvalidTarget naming the instance", err)
	}
}
