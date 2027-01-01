package wafv2_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awswaf "github.com/aws/aws-sdk-go-v2/service/wafv2"
	waftypes "github.com/aws/aws-sdk-go-v2/service/wafv2/types"
)

func TestSDKEmptyListsAreNotNull(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	acls, err := c.ListWebACLs(ctx, &awswaf.ListWebACLsInput{Scope: waftypes.ScopeRegional})
	if err != nil || acls.WebACLs == nil {
		t.Fatalf("WebACLs = %v, err = %v; want empty non-nil slice", acls.WebACLs, err)
	}

	sets, err := c.ListIPSets(ctx, &awswaf.ListIPSetsInput{Scope: waftypes.ScopeRegional})
	if err != nil || sets.IPSets == nil {
		t.Fatalf("IPSets = %v, err = %v; want empty non-nil slice", sets.IPSets, err)
	}
}

func TestSDKNamePatternRejected(t *testing.T) {
	c := newWAFClient(t)

	_, err := c.CreateIPSet(context.Background(), &awswaf.CreateIPSetInput{
		Name: aws.String("bad name/with:chars"), Scope: waftypes.ScopeRegional,
		IPAddressVersion: waftypes.IPAddressVersionIpv4, Addresses: []string{},
	})

	var inv *waftypes.WAFInvalidParameterException
	if !errors.As(err, &inv) {
		t.Fatalf("want WAFInvalidParameterException, got %v", err)
	}
}

func TestSDKIPSetAddressValidation(t *testing.T) {
	c := newWAFClient(t)

	cases := []struct {
		name    string
		version waftypes.IPAddressVersion
		addrs   []string
	}{
		{"malformed", waftypes.IPAddressVersionIpv4, []string{"not-a-cidr"}},
		{"no-prefix", waftypes.IPAddressVersionIpv4, []string{"10.0.0.1"}},
		{"v6-under-v4", waftypes.IPAddressVersionIpv4, []string{"2001:db8::/32"}},
		{"v4-under-v6", waftypes.IPAddressVersionIpv6, []string{"10.0.0.0/8"}},
	}

	for _, tc := range cases {
		_, err := c.CreateIPSet(context.Background(), &awswaf.CreateIPSetInput{
			Name: aws.String("set-" + tc.name), Scope: waftypes.ScopeRegional,
			IPAddressVersion: tc.version, Addresses: tc.addrs,
		})

		var inv *waftypes.WAFInvalidParameterException
		if !errors.As(err, &inv) {
			t.Errorf("%s: want WAFInvalidParameterException, got %v", tc.name, err)
		}
	}

	_, err := c.CreateIPSet(context.Background(), &awswaf.CreateIPSetInput{
		Name: aws.String("good"), Scope: waftypes.ScopeRegional,
		IPAddressVersion: waftypes.IPAddressVersionIpv6, Addresses: []string{"2001:db8::/32"},
	})
	if err != nil {
		t.Fatalf("valid IPv6 set rejected: %v", err)
	}
}

func TestSDKAssociateCloudFrontACLRejected(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	acl, err := c.CreateWebACL(ctx, &awswaf.CreateWebACLInput{
		Name: aws.String("cf-acl"), Scope: waftypes.ScopeCloudfront,
		DefaultAction:    &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}},
		VisibilityConfig: visConfig("cf-acl"),
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.AssociateWebACL(ctx, &awswaf.AssociateWebACLInput{
		WebACLArn:   acl.Summary.ARN,
		ResourceArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/x/1"),
	})

	var inv *waftypes.WAFInvalidParameterException
	if !errors.As(err, &inv) {
		t.Fatalf("want WAFInvalidParameterException, got %v", err)
	}
}

func TestSDKPutPermissionPolicyErrors(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	acl, err := c.CreateWebACL(ctx, &awswaf.CreateWebACLInput{
		Name: aws.String("polacl"), Scope: waftypes.ScopeRegional,
		DefaultAction: &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}}, VisibilityConfig: visConfig("polacl"),
	})
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	rg, err := c.CreateRuleGroup(ctx, &awswaf.CreateRuleGroupInput{
		Name: aws.String("polrg2"), Scope: waftypes.ScopeRegional, Capacity: aws.Int64(10), VisibilityConfig: visConfig("polrg2"),
	})
	if err != nil {
		t.Fatalf("CreateRuleGroup: %v", err)
	}

	good := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*",` +
		`"Action":["wafv2:CreateWebACL","wafv2:UpdateWebACL","wafv2:PutFirewallManagerRuleGroups"]}]}`

	_, err = c.PutPermissionPolicy(ctx, &awswaf.PutPermissionPolicyInput{ResourceArn: acl.Summary.ARN, Policy: aws.String(good)})

	var inv *waftypes.WAFInvalidParameterException
	if !errors.As(err, &inv) {
		t.Fatalf("web ACL ARN: want WAFInvalidParameterException, got %v", err)
	}

	_, err = c.PutPermissionPolicy(ctx, &awswaf.PutPermissionPolicyInput{ResourceArn: rg.Summary.ARN, Policy: aws.String(`{"Version":"2012-10-17","Statement":[]}`)})

	var badPol *waftypes.WAFInvalidPermissionPolicyException
	if !errors.As(err, &badPol) {
		t.Fatalf("bad policy: want WAFInvalidPermissionPolicyException, got %v", err)
	}

	if _, err = c.PutPermissionPolicy(ctx, &awswaf.PutPermissionPolicyInput{ResourceArn: rg.Summary.ARN, Policy: aws.String(good)}); err != nil {
		t.Fatalf("valid policy: %v", err)
	}
}

func TestSDKGetSampledRequests(t *testing.T) {
	ctx := context.Background()
	c := newWAFClient(t)

	acl, err := c.CreateWebACL(ctx, &awswaf.CreateWebACLInput{
		Name: aws.String("sampacl"), Scope: waftypes.ScopeRegional,
		DefaultAction: &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}}, VisibilityConfig: visConfig("sampacl"),
	})
	if err != nil {
		t.Fatalf("CreateWebACL: %v", err)
	}

	now := time.Now()
	window := &waftypes.TimeWindow{StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now)}
	req := func(arn, metric string, max int64) *awswaf.GetSampledRequestsInput {
		return &awswaf.GetSampledRequestsInput{
			WebAclArn: aws.String(arn), RuleMetricName: aws.String(metric), Scope: waftypes.ScopeRegional,
			MaxItems: aws.Int64(max), TimeWindow: window,
		}
	}

	out, err := c.GetSampledRequests(ctx, req(aws.ToString(acl.Summary.ARN), "sampacl", 10))
	if err != nil || out.SampledRequests == nil || out.PopulationSize != 0 || out.TimeWindow == nil {
		t.Fatalf("happy path: out=%+v err=%v", out, err)
	}

	var inv *waftypes.WAFInvalidParameterException
	if _, err = c.GetSampledRequests(ctx, req(aws.ToString(acl.Summary.ARN), "sampacl", 501)); !errors.As(err, &inv) {
		t.Fatalf("MaxItems 501: want WAFInvalidParameterException, got %v", err)
	}

	var nf *waftypes.WAFNonexistentItemException
	if _, err = c.GetSampledRequests(ctx, req(aws.ToString(acl.Summary.ARN), "wrong", 10)); !errors.As(err, &nf) {
		t.Fatalf("unknown metric: want WAFNonexistentItemException, got %v", err)
	}

	if _, err = c.GetSampledRequests(ctx, req(aws.ToString(acl.Summary.ARN)+"x", "sampacl", 10)); !errors.As(err, &nf) {
		t.Fatalf("missing ACL: want WAFNonexistentItemException, got %v", err)
	}
}
