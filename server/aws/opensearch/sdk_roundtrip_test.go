package opensearch_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsos "github.com/aws/aws-sdk-go-v2/service/opensearch"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func newOSClient(t *testing.T) *awsos.Client {
	t.Helper()

	cloud := cloudemu.NewAWS()
	srv := awsserver.New(awsserver.Drivers{OpenSearch: cloud.OpenSearch})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awsos.NewFromConfig(cfg, func(o *awsos.Options) {
		o.BaseEndpoint = aws.String(ts.URL)
	})
}

func TestSDKDomainLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	create, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{
		DomainName:    aws.String("sdk-domain"),
		EngineVersion: aws.String("OpenSearch_2.11"),
		ClusterConfig: &ostypes.ClusterConfig{
			InstanceType:  ostypes.OpenSearchPartitionInstanceTypeT3SmallSearch,
			InstanceCount: aws.Int32(2),
		},
		TagList: []ostypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	arn := aws.ToString(create.DomainStatus.ARN)
	if !strings.Contains(arn, ":es:") {
		t.Fatalf("unexpected ARN: %s", arn)
	}

	desc, err := c.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: aws.String("sdk-domain")})
	if err != nil {
		t.Fatalf("DescribeDomain: %v", err)
	}

	if aws.ToInt32(desc.DomainStatus.ClusterConfig.InstanceCount) != 2 {
		t.Fatalf("instance count = %d, want 2", aws.ToInt32(desc.DomainStatus.ClusterConfig.InstanceCount))
	}

	if aws.ToString(desc.DomainStatus.Endpoint) == "" {
		t.Fatalf("expected non-empty endpoint")
	}

	// UpdateDomainConfig.
	upd, err := c.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName: aws.String("sdk-domain"),
		ClusterConfig: &ostypes.ClusterConfig{
			InstanceType:  ostypes.OpenSearchPartitionInstanceTypeM6gLargeSearch,
			InstanceCount: aws.Int32(4),
		},
	})
	if err != nil {
		t.Fatalf("UpdateDomainConfig: %v", err)
	}

	if aws.ToInt32(upd.DomainConfig.ClusterConfig.Options.InstanceCount) != 4 {
		t.Fatalf("updated count = %d, want 4", aws.ToInt32(upd.DomainConfig.ClusterConfig.Options.InstanceCount))
	}

	// ListDomainNames.
	names, err := c.ListDomainNames(ctx, &awsos.ListDomainNamesInput{})
	if err != nil {
		t.Fatalf("ListDomainNames: %v", err)
	}

	if len(names.DomainNames) != 1 || aws.ToString(names.DomainNames[0].DomainName) != "sdk-domain" {
		t.Fatalf("unexpected domain names: %+v", names.DomainNames)
	}

	// DeleteDomain.
	if _, err := c.DeleteDomain(ctx, &awsos.DeleteDomainInput{DomainName: aws.String("sdk-domain")}); err != nil {
		t.Fatalf("DeleteDomain: %v", err)
	}

	names, _ = c.ListDomainNames(ctx, &awsos.ListDomainNamesInput{})
	if len(names.DomainNames) != 0 {
		t.Fatalf("expected no domains after delete, got %+v", names.DomainNames)
	}
}

func TestSDKTags(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	create, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("tag-domain")})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	arn := create.DomainStatus.ARN

	if _, err := c.AddTags(ctx, &awsos.AddTagsInput{
		ARN:     arn,
		TagList: []ostypes.Tag{{Key: aws.String("team"), Value: aws.String("platform")}},
	}); err != nil {
		t.Fatalf("AddTags: %v", err)
	}

	tags, err := c.ListTags(ctx, &awsos.ListTagsInput{ARN: arn})
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}

	if len(tags.TagList) != 1 || aws.ToString(tags.TagList[0].Key) != "team" {
		t.Fatalf("unexpected tags: %+v", tags.TagList)
	}

	if _, err := c.RemoveTags(ctx, &awsos.RemoveTagsInput{ARN: arn, TagKeys: []string{"team"}}); err != nil {
		t.Fatalf("RemoveTags: %v", err)
	}

	tags, _ = c.ListTags(ctx, &awsos.ListTagsInput{ARN: arn})
	if len(tags.TagList) != 0 {
		t.Fatalf("expected no tags after remove, got %+v", tags.TagList)
	}
}

func TestSDKDescribeMissingReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	_, err := c.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: aws.String("missing-domain")})
	if err == nil {
		t.Fatal("expected error for missing domain")
	}

	var nf *ostypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			t.Fatalf("want ResourceNotFoundException, got %q", apiErr.ErrorCode())
		}

		t.Fatalf("want ResourceNotFoundException, got %v", err)
	}
}

func TestSDKCreateDuplicateReturnsAlreadyExists(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	if _, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("dup-domain")}); err != nil {
		t.Fatalf("first create: %v", err)
	}

	_, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("dup-domain")})
	if err == nil {
		t.Fatal("expected duplicate error")
	}

	var exists *ostypes.ResourceAlreadyExistsException
	if !errors.As(err, &exists) {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			t.Fatalf("want ResourceAlreadyExistsException, got %q", apiErr.ErrorCode())
		}

		t.Fatalf("want ResourceAlreadyExistsException, got %v", err)
	}
}

func TestSDKCreateInvalidNameReturnsValidation(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	_, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("A")})
	if err == nil {
		t.Fatal("expected validation error")
	}

	var ve *ostypes.ValidationException
	if !errors.As(err, &ve) {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			t.Fatalf("want ValidationException, got %q", apiErr.ErrorCode())
		}

		t.Fatalf("want ValidationException, got %v", err)
	}
}

func TestSDKDescribeDomainConfigEnvelope(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	if _, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{
		DomainName:    aws.String("cfg-domain"),
		EngineVersion: aws.String("OpenSearch_2.11"),
		EBSOptions: &ostypes.EBSOptions{
			EBSEnabled: aws.Bool(true),
			VolumeType: ostypes.VolumeTypeGp3,
			VolumeSize: aws.Int32(20),
		},
		VPCOptions: &ostypes.VPCOptions{
			SubnetIds: []string{"subnet-aaa", "subnet-bbb"},
		},
		EncryptionAtRestOptions: &ostypes.EncryptionAtRestOptions{
			Enabled: aws.Bool(true),
		},
	}); err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	cfg, err := c.DescribeDomainConfig(ctx, &awsos.DescribeDomainConfigInput{DomainName: aws.String("cfg-domain")})
	if err != nil {
		t.Fatalf("DescribeDomainConfig: %v", err)
	}

	dc := cfg.DomainConfig

	if dc.EBSOptions == nil || dc.EBSOptions.Options == nil {
		t.Fatalf("EBSOptions envelope not populated: %+v", dc.EBSOptions)
	}

	if got := aws.ToInt32(dc.EBSOptions.Options.VolumeSize); got != 20 {
		t.Fatalf("EBSOptions.Options.VolumeSize = %d, want 20", got)
	}

	if dc.EBSOptions.Status == nil || dc.EBSOptions.Status.State != ostypes.OptionStateActive {
		t.Fatalf("EBSOptions.Status.State not Active: %+v", dc.EBSOptions.Status)
	}

	if dc.VPCOptions == nil || dc.VPCOptions.Options == nil {
		t.Fatalf("VPCOptions envelope not populated: %+v", dc.VPCOptions)
	}

	if dc.EncryptionAtRestOptions == nil || dc.EncryptionAtRestOptions.Options == nil ||
		!aws.ToBool(dc.EncryptionAtRestOptions.Options.Enabled) {
		t.Fatalf("EncryptionAtRestOptions envelope not populated: %+v", dc.EncryptionAtRestOptions)
	}

	// Modeled blocks stay wrapped too.
	if dc.ClusterConfig == nil || dc.ClusterConfig.Options == nil || dc.ClusterConfig.Status == nil {
		t.Fatalf("ClusterConfig envelope regressed: %+v", dc.ClusterConfig)
	}

	// UpdateDomainConfig response returns the changed block in the envelope.
	upd, err := c.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName: aws.String("cfg-domain"),
		EBSOptions: &ostypes.EBSOptions{
			EBSEnabled: aws.Bool(true),
			VolumeType: ostypes.VolumeTypeGp3,
			VolumeSize: aws.Int32(50),
		},
	})
	if err != nil {
		t.Fatalf("UpdateDomainConfig: %v", err)
	}

	if upd.DomainConfig.EBSOptions == nil || upd.DomainConfig.EBSOptions.Options == nil ||
		aws.ToInt32(upd.DomainConfig.EBSOptions.Options.VolumeSize) != 50 {
		t.Fatalf("UpdateDomainConfig EBS envelope = %+v, want VolumeSize=50", upd.DomainConfig.EBSOptions)
	}
}

// TestSDKUpdateDomainConfigPartialUpdate proves UpdateDomainConfig is a real
// field-level merge over the wire: a second call that sends only ClusterConfig
// (WarmCount) and only EBSOptions (VolumeType) must not revert the
// InstanceType/InstanceCount and VolumeSize/EBSEnabled an earlier call set.
func TestSDKUpdateDomainConfigPartialUpdate(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	if _, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{
		DomainName:    aws.String("partial-domain"),
		EngineVersion: aws.String("OpenSearch_2.11"),
	}); err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	if _, err := c.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName: aws.String("partial-domain"),
		ClusterConfig: &ostypes.ClusterConfig{
			InstanceType:  ostypes.OpenSearchPartitionInstanceTypeM6gLargeSearch,
			InstanceCount: aws.Int32(3),
		},
		EBSOptions: &ostypes.EBSOptions{
			EBSEnabled: aws.Bool(true),
			VolumeType: ostypes.VolumeTypeGp2,
			VolumeSize: aws.Int32(100),
		},
	}); err != nil {
		t.Fatalf("first UpdateDomainConfig: %v", err)
	}

	// Second call touches only WarmCount and VolumeType; every other field is
	// left off the wire entirely (the SDK omits nil pointer fields).
	upd, err := c.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName: aws.String("partial-domain"),
		ClusterConfig: &ostypes.ClusterConfig{
			WarmCount: aws.Int32(2),
		},
		EBSOptions: &ostypes.EBSOptions{
			VolumeType: ostypes.VolumeTypeGp3,
		},
	})
	if err != nil {
		t.Fatalf("second UpdateDomainConfig: %v", err)
	}

	cc := upd.DomainConfig.ClusterConfig.Options
	if cc == nil || cc.InstanceType != ostypes.OpenSearchPartitionInstanceTypeM6gLargeSearch || aws.ToInt32(cc.InstanceCount) != 3 {
		t.Fatalf("second update reverted ClusterConfig fields it did not send: %+v", cc)
	}

	if aws.ToInt32(cc.WarmCount) != 2 {
		t.Fatalf("second update did not apply WarmCount: %+v", cc)
	}

	ebs := upd.DomainConfig.EBSOptions.Options
	if ebs == nil || !aws.ToBool(ebs.EBSEnabled) || aws.ToInt32(ebs.VolumeSize) != 100 {
		t.Fatalf("second update reverted EBSOptions fields it did not send: %+v", ebs)
	}

	if ebs.VolumeType != ostypes.VolumeTypeGp3 {
		t.Fatalf("second update did not apply VolumeType: %+v", ebs)
	}

	// DescribeDomainConfig must reflect the same merged state.
	desc, err := c.DescribeDomainConfig(ctx, &awsos.DescribeDomainConfigInput{DomainName: aws.String("partial-domain")})
	if err != nil {
		t.Fatalf("DescribeDomainConfig: %v", err)
	}

	descCC := desc.DomainConfig.ClusterConfig.Options
	if descCC == nil || descCC.InstanceType != ostypes.OpenSearchPartitionInstanceTypeM6gLargeSearch ||
		aws.ToInt32(descCC.InstanceCount) != 3 || aws.ToInt32(descCC.WarmCount) != 2 {
		t.Fatalf("DescribeDomainConfig did not reflect merged ClusterConfig: %+v", descCC)
	}

	descEBS := desc.DomainConfig.EBSOptions.Options
	if descEBS == nil || !aws.ToBool(descEBS.EBSEnabled) || aws.ToInt32(descEBS.VolumeSize) != 100 || descEBS.VolumeType != ostypes.VolumeTypeGp3 {
		t.Fatalf("DescribeDomainConfig did not reflect merged EBSOptions: %+v", descEBS)
	}
}

// TestSDKMinimalDomainAlwaysReturnsOptionBlocks guards a real-user divergence:
// the terraform aws_opensearch_domain read path flattens CognitoOptions and
// EBSOptions without a nil check, so a domain created without them must still
// echo the defaults real AWS always returns. Before the fix, DescribeDomain
// omitted these blocks and the provider panicked with a nil dereference.
func TestSDKMinimalDomainAlwaysReturnsOptionBlocks(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	create, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("minimal-dom")})
	if err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	assertAlwaysPresent := func(t *testing.T, ds *ostypes.DomainStatus, where string) {
		t.Helper()

		if ds.CognitoOptions == nil {
			t.Fatalf("%s: CognitoOptions must always be present (real AWS returns {Enabled:false})", where)
		}

		if aws.ToBool(ds.CognitoOptions.Enabled) {
			t.Fatalf("%s: CognitoOptions.Enabled should default to false, got true", where)
		}

		if ds.EBSOptions == nil {
			t.Fatalf("%s: EBSOptions must always be present", where)
		}

		if ds.EncryptionAtRestOptions == nil || ds.NodeToNodeEncryptionOptions == nil {
			t.Fatalf("%s: encryption option blocks must always be present", where)
		}
	}

	assertAlwaysPresent(t, create.DomainStatus, "CreateDomain")

	desc, err := c.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: aws.String("minimal-dom")})
	if err != nil {
		t.Fatalf("DescribeDomain: %v", err)
	}

	assertAlwaysPresent(t, desc.DomainStatus, "DescribeDomain")
}

func TestSDKVPCDomainEndpoints(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	// VPC-access domain: no public Endpoint, Endpoints["vpc"] set, VPCId derived.
	vpc, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{
		DomainName: aws.String("vpc-domain"),
		VPCOptions: &ostypes.VPCOptions{SubnetIds: []string{"subnet-123"}},
	})
	if err != nil {
		t.Fatalf("CreateDomain (vpc): %v", err)
	}

	if aws.ToString(vpc.DomainStatus.Endpoint) != "" {
		t.Fatalf("VPC domain should have empty Endpoint, got %q", aws.ToString(vpc.DomainStatus.Endpoint))
	}

	if vpc.DomainStatus.Endpoints["vpc"] == "" {
		t.Fatalf("VPC domain should expose Endpoints[vpc], got %+v", vpc.DomainStatus.Endpoints)
	}

	desc, err := c.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: aws.String("vpc-domain")})
	if err != nil {
		t.Fatalf("DescribeDomain (vpc): %v", err)
	}

	if desc.DomainStatus.VPCOptions == nil || aws.ToString(desc.DomainStatus.VPCOptions.VPCId) == "" {
		t.Fatalf("VPCOptions.VPCId not enriched: %+v", desc.DomainStatus.VPCOptions)
	}

	// Public domain: keeps its single Endpoint, no vpc key.
	pub, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{DomainName: aws.String("pub-domain")})
	if err != nil {
		t.Fatalf("CreateDomain (public): %v", err)
	}

	if aws.ToString(pub.DomainStatus.Endpoint) == "" {
		t.Fatalf("public domain should have an Endpoint")
	}

	if _, ok := pub.DomainStatus.Endpoints["vpc"]; ok {
		t.Fatalf("public domain should not expose Endpoints[vpc], got %+v", pub.DomainStatus.Endpoints)
	}
}

func TestSDKVersionsAndPackages(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)

	versions, err := c.ListVersions(ctx, &awsos.ListVersionsInput{})
	if err != nil || len(versions.Versions) == 0 {
		t.Fatalf("ListVersions: %v len=%d", err, len(versions.Versions))
	}

	pkg, err := c.CreatePackage(ctx, &awsos.CreatePackageInput{
		PackageName: aws.String("my-dict"),
		PackageType: ostypes.PackageTypeTxtDictionary,
		PackageSource: &ostypes.PackageSource{
			S3BucketName: aws.String("bucket"),
			S3Key:        aws.String("dict.txt"),
		},
	})
	if err != nil {
		t.Fatalf("CreatePackage: %v", err)
	}

	if aws.ToString(pkg.PackageDetails.PackageID) == "" {
		t.Fatalf("expected package id")
	}

	listed, err := c.DescribePackages(ctx, &awsos.DescribePackagesInput{})
	if err != nil || len(listed.PackageDetailsList) != 1 {
		t.Fatalf("DescribePackages: %v len=%d", err, len(listed.PackageDetailsList))
	}
}

// TestSDKZoneAwarenessConfigRoundTrip checks ZoneAwarenessConfig is read back
// after a create and a config update.
func TestSDKZoneAwarenessConfigRoundTrip(t *testing.T) {
	ctx := context.Background()
	c := newOSClient(t)
	name := aws.String("zones")

	if _, err := c.CreateDomain(ctx, &awsos.CreateDomainInput{
		DomainName: name,
		ClusterConfig: &ostypes.ClusterConfig{
			ZoneAwarenessEnabled: aws.Bool(true),
			ZoneAwarenessConfig:  &ostypes.ZoneAwarenessConfig{AvailabilityZoneCount: aws.Int32(3)},
		},
	}); err != nil {
		t.Fatalf("CreateDomain: %v", err)
	}

	assertZoneCount := func(want int32) {
		t.Helper()

		desc, err := c.DescribeDomain(ctx, &awsos.DescribeDomainInput{DomainName: name})
		if err != nil {
			t.Fatalf("DescribeDomain: %v", err)
		}

		zones := desc.DomainStatus.ClusterConfig.ZoneAwarenessConfig
		if zones == nil || aws.ToInt32(zones.AvailabilityZoneCount) != want {
			t.Fatalf("ZoneAwarenessConfig = %+v, want %d zones", zones, want)
		}
	}

	assertZoneCount(3)

	if _, err := c.UpdateDomainConfig(ctx, &awsos.UpdateDomainConfigInput{
		DomainName:    name,
		ClusterConfig: &ostypes.ClusterConfig{ZoneAwarenessConfig: &ostypes.ZoneAwarenessConfig{AvailabilityZoneCount: aws.Int32(2)}},
	}); err != nil {
		t.Fatalf("UpdateDomainConfig: %v", err)
	}

	assertZoneCount(2)
}
