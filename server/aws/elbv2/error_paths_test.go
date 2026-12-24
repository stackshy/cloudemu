package elbv2_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awselbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"

	"github.com/stackshy/cloudemu/v2"
	elbv2pkg "github.com/stackshy/cloudemu/v2/server/aws/elbv2"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
)

// Every handler answers an unknown resource with a 400 query error rather than
// a 200 or a 500.
func TestUnknownResourceErrorPaths(t *testing.T) {
	env := newTrustEnv(t)

	const (
		lb = "arn:aws:elasticloadbalancing:us-east-1:000000000000:loadbalancer/app/nope/0000000000000000"
		li = "arn:aws:elasticloadbalancing:us-east-1:000000000000:listener/app/nope/0000000000000000/0000000000000000"
		tg = "arn:aws:elasticloadbalancing:us-east-1:000000000000:targetgroup/nope/0000000000000000"
		ru = "arn:aws:elasticloadbalancing:us-east-1:000000000000:listener-rule/app/nope/0000000000000000/0000000000000000/0000000000000000"
		ts = "arn:aws:elasticloadbalancing:us-east-1:000000000000:truststore/nope/0000000000000000"
	)

	cases := []url.Values{
		{"Action": {"DeleteRule"}, "RuleArn": {ru}},
		{"Action": {"ModifyRule"}, "RuleArn": {ru}},
		{"Action": {"ModifyLoadBalancerAttributes"}, "LoadBalancerArn": {lb},
			"Attributes.member.1.Key": {"idle_timeout.timeout_seconds"}, "Attributes.member.1.Value": {"30"}},
		{"Action": {"DescribeLoadBalancerAttributes"}, "LoadBalancerArn": {lb}},
		{"Action": {"DescribeTargetGroupAttributes"}, "TargetGroupArn": {tg}},
		{"Action": {"ModifyTargetGroupAttributes"}, "TargetGroupArn": {tg},
			"Attributes.member.1.Key": {"deregistration_delay.timeout_seconds"}, "Attributes.member.1.Value": {"30"}},
		{"Action": {"DescribeListenerAttributes"}, "ListenerArn": {li}},
		{"Action": {"ModifyListenerAttributes"}, "ListenerArn": {li},
			"Attributes.member.1.Key": {"tcp.idle_timeout.seconds"}, "Attributes.member.1.Value": {"60"}},
		{"Action": {"DescribeListenerCertificates"}, "ListenerArn": {li}},
		{"Action": {"AddListenerCertificates"}, "ListenerArn": {li}, "Certificates.member.1.CertificateArn": {"arn:aws:acm:us-east-1:1:certificate/x"}},
		{"Action": {"RemoveListenerCertificates"}, "ListenerArn": {li}, "Certificates.member.1.CertificateArn": {"arn:aws:acm:us-east-1:1:certificate/x"}},
		{"Action": {"SetSecurityGroups"}, "LoadBalancerArn": {lb}, "SecurityGroups.member.1": {"sg-1"}},
		{"Action": {"SetSubnets"}, "LoadBalancerArn": {lb}, "Subnets.member.1": {"subnet-1"}},
		{"Action": {"SetIpAddressType"}, "LoadBalancerArn": {lb}, "IpAddressType": {"ipv4"}},
		{"Action": {"DeregisterTargets"}, "TargetGroupArn": {tg}, "Targets.member.1.Id": {"i-1"}},
		{"Action": {"ModifyTargetGroup"}, "TargetGroupArn": {tg}, "HealthCheckPath": {"/"}},
		{"Action": {"ModifyListener"}, "ListenerArn": {li}, "Port": {"81"}},
		{"Action": {"ModifyTrustStore"}, "TrustStoreArn": {ts}, "CaCertificatesBundleS3Bucket": {"pki"}, "CaCertificatesBundleS3Key": {"ca.pem"}},
		{"Action": {"GetTrustStoreCaCertificatesBundle"}, "TrustStoreArn": {ts}},
		{"Action": {"DescribeTrustStoreAssociations"}, "TrustStoreArn": {ts}},
		{"Action": {"DeleteSharedTrustStoreAssociation"}, "TrustStoreArn": {ts}, "ResourceArn": {lb}},
		{"Action": {"AddTrustStoreRevocations"}, "TrustStoreArn": {ts},
			"RevocationContents.member.1.S3Bucket": {"pki"}, "RevocationContents.member.1.S3Key": {"dir/my crl.pem"}},
		{"Action": {"GetTrustStoreRevocationContent"}, "TrustStoreArn": {ts}, "RevocationId": {"1"}},
		{"Action": {"DescribeTrustStores"}, "TrustStoreArns.member.1": {ts}},
	}

	for _, form := range cases {
		action := form.Get("Action")

		t.Run(action, func(t *testing.T) {
			code, body := env.rawQuery(t, form)
			if code != http.StatusBadRequest || !strings.Contains(body, "<Code>") {
				t.Fatalf("%s: %d %s", action, code, body)
			}
		})
	}
}

func TestIAMChecksNameTheQueryAction(t *testing.T) {
	h := elbv2pkg.New(cloudemu.NewAWS().ELB)

	if h.IAMService() != "elasticloadbalancing" {
		t.Fatalf("service = %s", h.IAMService())
	}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("Action=CreateTrustStore&Name=x"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	if err := r.ParseForm(); err != nil {
		t.Fatal(err)
	}

	checks, ok := h.IAMChecks(r, awsauthz.Scope{})
	if !ok || len(checks) != 1 || checks[0].Action != "elasticloadbalancing:CreateTrustStore" {
		t.Fatalf("checks = %+v, %v", checks, ok)
	}
}

// DescribeListeners and DescribeRules filter by ARN within a parent, and
// DeleteRule removes the rule.
func TestSDKFilterByARNAndDeleteRule(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client

	lb, err := c.CreateLoadBalancer(ctx, &awselbv2.CreateLoadBalancerInput{Name: aws.String("filter-lb"), Subnets: []string{"subnet-1"}})
	if err != nil {
		t.Fatal(err)
	}

	lbARN := lb.LoadBalancers[0].LoadBalancerArn
	fixed := []elbv2types.Action{{Type: elbv2types.ActionTypeEnumFixedResponse,
		FixedResponseConfig: &elbv2types.FixedResponseActionConfig{StatusCode: aws.String("200")}}}

	var listeners []string

	for _, port := range []int32{80, 81} {
		out, err := c.CreateListener(ctx, &awselbv2.CreateListenerInput{
			LoadBalancerArn: lbARN, Protocol: elbv2types.ProtocolEnumHttp, Port: aws.Int32(port), DefaultActions: fixed,
		})
		if err != nil {
			t.Fatal(err)
		}

		listeners = append(listeners, aws.ToString(out.Listeners[0].ListenerArn))
	}

	got, err := c.DescribeListeners(ctx, &awselbv2.DescribeListenersInput{LoadBalancerArn: lbARN, ListenerArns: listeners[1:]})
	if err != nil || len(got.Listeners) != 1 || aws.ToString(got.Listeners[0].ListenerArn) != listeners[1] {
		t.Fatalf("filtered listeners = %+v, %v", got, err)
	}

	var rules []string

	for _, prio := range []int32{1, 2} {
		out, err := c.CreateRule(ctx, &awselbv2.CreateRuleInput{
			ListenerArn: aws.String(listeners[0]), Priority: aws.Int32(prio), Actions: fixed,
			Conditions: []elbv2types.RuleCondition{{Field: aws.String("path-pattern"), Values: []string{"/a"}}},
		})
		if err != nil {
			t.Fatal(err)
		}

		rules = append(rules, aws.ToString(out.Rules[0].RuleArn))
	}

	gotRules, err := c.DescribeRules(ctx, &awselbv2.DescribeRulesInput{ListenerArn: aws.String(listeners[0]), RuleArns: rules[:1]})
	if err != nil || len(gotRules.Rules) != 1 || aws.ToString(gotRules.Rules[0].RuleArn) != rules[0] {
		t.Fatalf("filtered rules = %+v, %v", gotRules, err)
	}

	if _, err = c.DeleteRule(ctx, &awselbv2.DeleteRuleInput{RuleArn: aws.String(rules[0])}); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}

	if _, err = c.DescribeRules(ctx, &awselbv2.DescribeRulesInput{RuleArns: rules[:1]}); apiCode(err) != "RuleNotFound" {
		t.Fatalf("describe deleted rule: %v", err)
	}
}
