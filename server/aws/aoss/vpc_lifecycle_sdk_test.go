package aoss_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsaoss "github.com/aws/aws-sdk-go-v2/service/opensearchserverless"
	aosstypes "github.com/aws/aws-sdk-go-v2/service/opensearchserverless/types"

	"github.com/stackshy/cloudemu/v2"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type netEnv struct {
	c       *awsaoss.Client
	cloud   *awsprovider.Provider
	vpc     string
	subnets []string
	sgs     []string
}

func newNetEnv(t *testing.T) *netEnv {
	t.Helper()

	ctx := context.Background()
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{AOSS: cloud.AOSS}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	env := &netEnv{cloud: cloud, c: awsaoss.NewFromConfig(cfg, func(o *awsaoss.Options) { o.BaseEndpoint = aws.String(ts.URL) })}

	vpc, err := cloud.VPC.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	env.vpc = vpc.ID

	for i, cidr := range []string{"10.0.1.0/24", "10.0.2.0/24"} {
		s, serr := cloud.VPC.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vpc.ID, CIDRBlock: cidr, AvailabilityZone: "us-east-1a"})
		if serr != nil {
			t.Fatalf("subnet %d: %v", i, serr)
		}

		env.subnets = append(env.subnets, s.ID)
	}

	for _, n := range []string{"sg-a", "sg-b"} {
		sg, serr := cloud.VPC.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{Name: n, Description: n, VPCID: vpc.ID})
		if serr != nil {
			t.Fatal(serr)
		}

		env.sgs = append(env.sgs, sg.ID)
	}

	return env
}

func TestSDKVpcEndpointLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newNetEnv(t)

	create, err := e.c.CreateVpcEndpoint(ctx, &awsaoss.CreateVpcEndpointInput{
		Name: aws.String("my-endpoint"), VpcId: aws.String(e.vpc),
		SubnetIds: e.subnets[:1], SecurityGroupIds: e.sgs[:1],
	})
	if err != nil {
		t.Fatalf("CreateVpcEndpoint: %v", err)
	}

	id := aws.ToString(create.CreateVpcEndpointDetail.Id)
	if !regexp.MustCompile(`^vpce-[0-9a-z]+$`).MatchString(id) {
		t.Fatalf("bad vpce id %q", id)
	}

	if create.CreateVpcEndpointDetail.Status != aosstypes.VpcEndpointStatusPending {
		t.Fatalf("create status = %s, want PENDING", create.CreateVpcEndpointDetail.Status)
	}

	get, err := e.c.BatchGetVpcEndpoint(ctx, &awsaoss.BatchGetVpcEndpointInput{Ids: []string{id}})
	if err != nil || len(get.VpcEndpointDetails) != 1 {
		t.Fatalf("BatchGetVpcEndpoint: %v %+v", err, get)
	}

	d := get.VpcEndpointDetails[0]
	if d.Status != aosstypes.VpcEndpointStatusActive || aws.ToString(d.VpcId) != e.vpc ||
		len(d.SubnetIds) != 1 || len(d.SecurityGroupIds) != 1 || aws.ToInt64(d.CreatedDate) == 0 {
		t.Fatalf("unexpected detail %+v", d)
	}

	// The endpoint is a real EC2 interface endpoint, visible through EC2.
	ec2eps, err := e.cloud.VPC.DescribeVPCEndpoints(ctx, []string{id})
	if err != nil || len(ec2eps) != 1 || ec2eps[0].VPCID != e.vpc {
		t.Fatalf("EC2 endpoint not found for %s: %v %+v", id, err, ec2eps)
	}

	upd, err := e.c.UpdateVpcEndpoint(ctx, &awsaoss.UpdateVpcEndpointInput{
		Id: aws.String(id), AddSubnetIds: e.subnets[1:], AddSecurityGroupIds: e.sgs[1:], RemoveSecurityGroupIds: e.sgs[:1],
	})
	if err != nil {
		t.Fatalf("UpdateVpcEndpoint: %v", err)
	}

	if len(upd.UpdateVpcEndpointDetail.SubnetIds) != 2 || len(upd.UpdateVpcEndpointDetail.SecurityGroupIds) != 1 ||
		upd.UpdateVpcEndpointDetail.SecurityGroupIds[0] != e.sgs[1] {
		t.Fatalf("unexpected update detail %+v", upd.UpdateVpcEndpointDetail)
	}

	list, err := e.c.ListVpcEndpoints(ctx, &awsaoss.ListVpcEndpointsInput{
		VpcEndpointFilters: &aosstypes.VpcEndpointFilters{Status: aosstypes.VpcEndpointStatusActive},
	})
	if err != nil || len(list.VpcEndpointSummaries) != 1 {
		t.Fatalf("ListVpcEndpoints: %v %+v", err, list)
	}

	if _, err = e.c.DeleteVpcEndpoint(ctx, &awsaoss.DeleteVpcEndpointInput{Id: aws.String(id)}); err != nil {
		t.Fatalf("DeleteVpcEndpoint: %v", err)
	}

	after, err := e.c.BatchGetVpcEndpoint(ctx, &awsaoss.BatchGetVpcEndpointInput{Ids: []string{id}})
	if err != nil || len(after.VpcEndpointDetails) != 0 || len(after.VpcEndpointErrorDetails) != 1 {
		t.Fatalf("expected endpoint reported missing: %v %+v", err, after)
	}

	if gone, _ := e.cloud.VPC.DescribeVPCEndpoints(ctx, []string{id}); len(gone) != 0 {
		t.Fatalf("EC2 endpoint survived delete")
	}
}

func TestSDKVpcEndpointValidation(t *testing.T) {
	ctx := context.Background()
	e := newNetEnv(t)

	in := func() *awsaoss.CreateVpcEndpointInput {
		return &awsaoss.CreateVpcEndpointInput{Name: aws.String("ep-one"), VpcId: aws.String(e.vpc), SubnetIds: e.subnets[:1]}
	}

	bad := in()
	bad.SubnetIds = []string{"subnet-0123456789abcdef0"}

	_, err := e.c.CreateVpcEndpoint(ctx, bad)

	var ve *aosstypes.ValidationException
	if !errors.As(err, &ve) {
		t.Fatalf("unknown subnet: want ValidationException, got %v", err)
	}

	bad = in()
	bad.VpcId = aws.String("vpc-0123456789abcdef0")

	if _, err = e.c.CreateVpcEndpoint(ctx, bad); !errors.As(err, &ve) {
		t.Fatalf("unknown vpc: want ValidationException, got %v", err)
	}

	bad = in()
	bad.Name = aws.String("A")

	if _, err = e.c.CreateVpcEndpoint(ctx, bad); !errors.As(err, &ve) {
		t.Fatalf("bad name: want ValidationException, got %v", err)
	}

	if _, err = e.c.CreateVpcEndpoint(ctx, in()); err != nil {
		t.Fatal(err)
	}

	var ce *aosstypes.ConflictException
	if _, err = e.c.CreateVpcEndpoint(ctx, in()); !errors.As(err, &ce) {
		t.Fatalf("duplicate name: want ConflictException, got %v", err)
	}

	var nf *aosstypes.ResourceNotFoundException
	if _, err = e.c.DeleteVpcEndpoint(ctx, &awsaoss.DeleteVpcEndpointInput{Id: aws.String("vpce-0123456789abcdef0")}); !errors.As(err, &nf) {
		t.Fatalf("delete missing: want ResourceNotFoundException, got %v", err)
	}
}

const lifecycleDoc = `{"Rules":[{"ResourceType":"index","Resource":["index/logs/*"],"MinIndexRetention":"15d"},` +
	`{"ResourceType":"index","Resource":["index/logs/audit*"],"NoMinIndexRetention":true}]}`

func TestSDKLifecyclePolicy(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	create, err := c.CreateLifecyclePolicy(ctx, &awsaoss.CreateLifecyclePolicyInput{
		Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention, Policy: aws.String(lifecycleDoc),
	})
	if err != nil {
		t.Fatalf("CreateLifecyclePolicy: %v", err)
	}

	v1 := aws.ToString(create.LifecyclePolicyDetail.PolicyVersion)
	if v1 == "" || create.LifecyclePolicyDetail.Policy == nil {
		t.Fatalf("missing version/policy: %+v", create.LifecyclePolicyDetail)
	}

	ids := []aosstypes.LifecyclePolicyIdentifier{
		{Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention},
		{Name: aws.String("missing"), Type: aosstypes.LifecyclePolicyTypeRetention},
	}

	get, err := c.BatchGetLifecyclePolicy(ctx, &awsaoss.BatchGetLifecyclePolicyInput{Identifiers: ids})
	if err != nil || len(get.LifecyclePolicyDetails) != 1 || len(get.LifecyclePolicyErrorDetails) != 1 {
		t.Fatalf("BatchGetLifecyclePolicy: %v %+v", err, get)
	}

	eff, err := c.BatchGetEffectiveLifecyclePolicy(ctx, &awsaoss.BatchGetEffectiveLifecyclePolicyInput{
		ResourceIdentifiers: []aosstypes.LifecyclePolicyResourceIdentifier{
			{Resource: aws.String("index/logs/app"), Type: aosstypes.LifecyclePolicyTypeRetention},
			{Resource: aws.String("index/logs/audit-1"), Type: aosstypes.LifecyclePolicyTypeRetention},
			{Resource: aws.String("index/other/x"), Type: aosstypes.LifecyclePolicyTypeRetention},
		},
	})
	if err != nil || len(eff.EffectiveLifecyclePolicyDetails) != 2 || len(eff.EffectiveLifecyclePolicyErrorDetails) != 1 {
		t.Fatalf("BatchGetEffectiveLifecyclePolicy: %v %+v", err, eff)
	}

	if aws.ToString(eff.EffectiveLifecyclePolicyDetails[0].RetentionPeriod) != "15d" ||
		!aws.ToBool(eff.EffectiveLifecyclePolicyDetails[1].NoMinRetentionPeriod) {
		t.Fatalf("most specific rule did not win: %+v", eff.EffectiveLifecyclePolicyDetails)
	}

	newDoc := `{"Rules":[{"ResourceType":"index","Resource":["index/logs/*"],"MinIndexRetention":"30d"}]}`

	upd, err := c.UpdateLifecyclePolicy(ctx, &awsaoss.UpdateLifecyclePolicyInput{
		Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention,
		PolicyVersion: aws.String(v1), Policy: aws.String(newDoc),
	})
	if err != nil {
		t.Fatalf("UpdateLifecyclePolicy: %v", err)
	}

	if aws.ToString(upd.LifecyclePolicyDetail.PolicyVersion) == v1 {
		t.Fatal("policyVersion not re-minted")
	}

	// The old version is now stale.
	var ce *aosstypes.ConflictException

	_, err = c.UpdateLifecyclePolicy(ctx, &awsaoss.UpdateLifecyclePolicyInput{
		Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention,
		PolicyVersion: aws.String(v1), Description: aws.String("x"),
	})
	if !errors.As(err, &ce) {
		t.Fatalf("stale version: want ConflictException, got %v", err)
	}

	list, err := c.ListLifecyclePolicies(ctx, &awsaoss.ListLifecyclePoliciesInput{Type: aosstypes.LifecyclePolicyTypeRetention})
	if err != nil || len(list.LifecyclePolicySummaries) != 1 {
		t.Fatalf("ListLifecyclePolicies: %v %+v", err, list)
	}

	if _, err = c.DeleteLifecyclePolicy(ctx, &awsaoss.DeleteLifecyclePolicyInput{
		Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention,
	}); err != nil {
		t.Fatalf("DeleteLifecyclePolicy: %v", err)
	}

	var nf *aosstypes.ResourceNotFoundException
	if _, err = c.DeleteLifecyclePolicy(ctx, &awsaoss.DeleteLifecyclePolicyInput{
		Name: aws.String("keep-logs"), Type: aosstypes.LifecyclePolicyTypeRetention,
	}); !errors.As(err, &nf) {
		t.Fatalf("second delete: want ResourceNotFoundException, got %v", err)
	}
}

func TestSDKLifecyclePolicyValidation(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	for name, doc := range map[string]string{
		"no-rules":    `{"Rules":[]}`,
		"bad-type":    `{"Rules":[{"ResourceType":"collection","Resource":["index/a/b"],"MinIndexRetention":"30d"}]}`,
		"no-ret":      `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"]}]}`,
		"both-ret":    `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"],"MinIndexRetention":"30d","NoMinIndexRetention":true}]}`,
		"too-short":   `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"],"MinIndexRetention":"12h"}]}`,
		"too-long":    `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"],"MinIndexRetention":"3651d"}]}`,
		"bad-format":  `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"],"MinIndexRetention":"30"}]}`,
		"bad-resouce": `{"Rules":[{"ResourceType":"index","Resource":["collection/a"],"MinIndexRetention":"30d"}]}`,
	} {
		var ve *aosstypes.ValidationException

		_, err := c.CreateLifecyclePolicy(ctx, &awsaoss.CreateLifecyclePolicyInput{
			Name: aws.String("pol-" + name), Type: aosstypes.LifecyclePolicyTypeRetention, Policy: aws.String(doc),
		})
		if !errors.As(err, &ve) {
			t.Errorf("%s: want ValidationException, got %v", name, err)
		}
	}

	ok := `{"Rules":[{"ResourceType":"index","Resource":["index/a/b"],"MinIndexRetention":"24h"}]}`
	if _, err := c.CreateLifecyclePolicy(ctx, &awsaoss.CreateLifecyclePolicyInput{
		Name: aws.String("dup-pol"), Type: aosstypes.LifecyclePolicyTypeRetention, Policy: aws.String(ok),
	}); err != nil {
		t.Fatal(err)
	}

	var ce *aosstypes.ConflictException

	if _, err := c.CreateLifecyclePolicy(ctx, &awsaoss.CreateLifecyclePolicyInput{
		Name: aws.String("dup-pol"), Type: aosstypes.LifecyclePolicyTypeRetention, Policy: aws.String(ok),
	}); !errors.As(err, &ce) {
		t.Fatalf("duplicate: want ConflictException, got %v", err)
	}
}

func TestSDKSecurityPolicyStaleVersion(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	if _, err := c.CreateSecurityPolicy(ctx, &awsaoss.CreateSecurityPolicyInput{
		Name: aws.String("sdk-enc"), Type: aosstypes.SecurityPolicyTypeEncryption, Policy: aws.String(encPolicyJSON),
	}); err != nil {
		t.Fatal(err)
	}

	var ce *aosstypes.ConflictException

	_, err := c.UpdateSecurityPolicy(ctx, &awsaoss.UpdateSecurityPolicyInput{
		Name: aws.String("sdk-enc"), Type: aosstypes.SecurityPolicyTypeEncryption,
		PolicyVersion: aws.String("AAAAAAAAAAAAAAAAAAAAAA=="), Description: aws.String("x"),
	})
	if !errors.As(err, &ce) {
		t.Fatalf("stale version: want ConflictException, got %v", err)
	}
}
