package wafv2_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awswaf "github.com/aws/aws-sdk-go-v2/service/wafv2"
	waftypes "github.com/aws/aws-sdk-go-v2/service/wafv2/types"
)

func byteMatchRule(name string, constraint waftypes.PositionalConstraint, transforms int) waftypes.Rule {
	tt := make([]waftypes.TextTransformation, 0, transforms)
	for i := 0; i < transforms; i++ {
		tt = append(tt, waftypes.TextTransformation{Priority: int32(i), Type: waftypes.TextTransformationTypeLowercase})
	}

	if len(tt) == 0 {
		tt = append(tt, waftypes.TextTransformation{Priority: 0, Type: waftypes.TextTransformationTypeNone})
	}

	return waftypes.Rule{
		Name: aws.String(name), Priority: 0,
		Statement: &waftypes.Statement{ByteMatchStatement: &waftypes.ByteMatchStatement{
			SearchString: []byte("x"), PositionalConstraint: constraint,
			FieldToMatch: &waftypes.FieldToMatch{UriPath: &waftypes.UriPath{}}, TextTransformations: tt,
		}},
		Action:           &waftypes.RuleAction{Block: &waftypes.BlockAction{}},
		VisibilityConfig: visConfig(name),
	}
}

func TestSDKCheckCapacityByStatementShape(t *testing.T) {
	c := newWAFClient(t)

	cases := []struct {
		name string
		rule waftypes.Rule
		want int64
	}{
		{"exactly", byteMatchRule("a", waftypes.PositionalConstraintExactly, 0), 2},
		{"contains", byteMatchRule("b", waftypes.PositionalConstraintContains, 0), 10},
		{"contains with 2 transformations", byteMatchRule("c", waftypes.PositionalConstraintContains, 2), 30},
	}

	for _, tc := range cases {
		out, err := c.CheckCapacity(context.Background(), &awswaf.CheckCapacityInput{
			Scope: waftypes.ScopeRegional, Rules: []waftypes.Rule{tc.rule},
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}

		if out.Capacity != tc.want {
			t.Fatalf("%s: capacity %d, want %d", tc.name, out.Capacity, tc.want)
		}
	}
}

func TestSDKRuleGroupTooSmallForByteMatch(t *testing.T) {
	c := newWAFClient(t)

	_, err := createRuleGroup(t, c, "tiny", 9, []waftypes.Rule{byteMatchRule("a", waftypes.PositionalConstraintContains, 0)})
	wantLimitsExceeded(t, err)

	if _, err = createRuleGroup(t, c, "exact", 10, []waftypes.Rule{byteMatchRule("a", waftypes.PositionalConstraintContains, 0)}); err != nil {
		t.Fatalf("capacity equal to need: %v", err)
	}
}

func TestSDKAssociateRejectsCloudFrontACLAndBadARNs(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	cf, err := c.CreateWebACL(ctx, &awswaf.CreateWebACLInput{
		Name: aws.String("cf"), Scope: waftypes.ScopeCloudfront,
		DefaultAction: &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}}, VisibilityConfig: visConfig("cf"),
	})
	if err != nil {
		t.Fatalf("CreateWebACL cloudfront: %v", err)
	}

	alb := "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/x/abc"

	_, err = c.AssociateWebACL(ctx, &awswaf.AssociateWebACLInput{WebACLArn: cf.Summary.ARN, ResourceArn: aws.String(alb)})

	var inv *waftypes.WAFInvalidParameterException
	if !errors.As(err, &inv) {
		t.Fatalf("CLOUDFRONT ACL: want WAFInvalidParameterException, got %v", err)
	}

	regional, err := createACL(c, "reg", nil)
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	for _, arn := range []string{"arn:aws:cloudfront::123456789012:distribution/E1", "garbage"} {
		_, err = c.AssociateWebACL(ctx, &awswaf.AssociateWebACLInput{WebACLArn: regional.Summary.ARN, ResourceArn: aws.String(arn)})
		if !errors.As(err, &inv) {
			t.Fatalf("%s: want WAFInvalidParameterException, got %v", arn, err)
		}
	}

	if _, err = c.AssociateWebACL(ctx, &awswaf.AssociateWebACLInput{WebACLArn: regional.Summary.ARN, ResourceArn: aws.String(alb)}); err != nil {
		t.Fatalf("ALB association: %v", err)
	}
}

func TestSDKIPSetRejectsBadCIDRs(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	for i, tc := range []struct {
		version waftypes.IPAddressVersion
		addr    string
	}{
		{waftypes.IPAddressVersionIpv4, "0.0.0.0/0"},
		{waftypes.IPAddressVersionIpv4, "2001:db8::/32"},
		{waftypes.IPAddressVersionIpv6, "10.0.0.0/8"},
		{waftypes.IPAddressVersionIpv4, "not-a-cidr"},
	} {
		_, err := c.CreateIPSet(ctx, &awswaf.CreateIPSetInput{
			Name: aws.String("ip" + string(rune('a'+i))), Scope: waftypes.ScopeRegional,
			IPAddressVersion: tc.version, Addresses: []string{tc.addr},
		})

		var inv *waftypes.WAFInvalidParameterException
		if !errors.As(err, &inv) {
			t.Fatalf("%s: want WAFInvalidParameterException, got %v", tc.addr, err)
		}
	}
}

func TestSDKEmptyListsAreEmptySlices(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	acls, err := c.ListWebACLs(ctx, &awswaf.ListWebACLsInput{Scope: waftypes.ScopeRegional})
	if err != nil || acls.WebACLs == nil || len(acls.WebACLs) != 0 {
		t.Fatalf("ListWebACLs: %v %v", acls, err)
	}

	logs, err := c.ListLoggingConfigurations(ctx, &awswaf.ListLoggingConfigurationsInput{Scope: waftypes.ScopeRegional})
	if err != nil || logs.LoggingConfigurations == nil {
		t.Fatalf("ListLoggingConfigurations: %v %v", logs, err)
	}
}
