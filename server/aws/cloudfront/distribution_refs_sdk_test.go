package cloudfront_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
)

func TestDistributionConfigValidationSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	cfg := sampleDistConfig("t1", "d", false)
	cfg.DefaultCacheBehavior.TargetOriginId = aws.String("nope")
	_, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	wantCode(t, err, "NoSuchOrigin")

	cfg = sampleDistConfig("t2", "d", false)
	cfg.Origins.Quantity = aws.Int32(3)
	_, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	wantCode(t, err, "InconsistentQuantities")

	cfg = sampleDistConfig("t3", "d", false)
	cfg.Aliases = &cftypes.Aliases{Quantity: aws.Int32(1), Items: []string{"www.example.com"}}

	if _, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg}); err != nil {
		t.Fatalf("first alias user: %v", err)
	}

	dup := sampleDistConfig("t4", "d", false)
	dup.Aliases = cfg.Aliases
	_, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: dup})
	wantCode(t, err, "CNAMEAlreadyExists")
}

func TestListDistributionsPagingSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	for i := range 3 {
		if _, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{
			DistributionConfig: sampleDistConfig(fmt.Sprint("p", i), "d", false),
		}); err != nil {
			t.Fatal(err)
		}
	}

	p1, err := c.ListDistributions(ctx, &awscf.ListDistributionsInput{MaxItems: aws.Int32(2)})
	if err != nil {
		t.Fatal(err)
	}

	l1 := p1.DistributionList
	if len(l1.Items) != 2 || !aws.ToBool(l1.IsTruncated) || aws.ToString(l1.NextMarker) == "" || aws.ToInt32(l1.MaxItems) != 2 {
		t.Fatalf("page 1 = %+v", l1)
	}

	p2, err := c.ListDistributions(ctx, &awscf.ListDistributionsInput{Marker: l1.NextMarker})
	if err != nil {
		t.Fatal(err)
	}

	if l2 := p2.DistributionList; len(l2.Items) != 1 || aws.ToBool(l2.IsTruncated) || aws.ToString(l2.Marker) != aws.ToString(l1.NextMarker) {
		t.Fatalf("page 2 = %+v", l2)
	}

	_, err = c.ListDistributions(ctx, &awscf.ListDistributionsInput{MaxItems: aws.Int32(0)})
	wantCode(t, err, "InvalidArgument")
}

func TestInvalidationQuantityAndPagingSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: sampleDistConfig("i1", "d", false)})
	if err != nil {
		t.Fatal(err)
	}

	id := dist.Distribution.Id

	_, err = c.CreateInvalidation(ctx, &awscf.CreateInvalidationInput{
		DistributionId: id,
		InvalidationBatch: &cftypes.InvalidationBatch{
			CallerReference: aws.String("x"), Paths: &cftypes.Paths{Quantity: aws.Int32(2), Items: []string{"/a"}},
		},
	})
	wantCode(t, err, "InconsistentQuantities")

	for i := range 3 {
		_, err = c.CreateInvalidation(ctx, &awscf.CreateInvalidationInput{
			DistributionId: id,
			InvalidationBatch: &cftypes.InvalidationBatch{
				CallerReference: aws.String(fmt.Sprint("c", i)), Paths: &cftypes.Paths{Quantity: aws.Int32(1), Items: []string{"/a"}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	p1, err := c.ListInvalidations(ctx, &awscf.ListInvalidationsInput{DistributionId: id, MaxItems: aws.Int32(2)})
	if err != nil {
		t.Fatal(err)
	}

	l1 := p1.InvalidationList
	if len(l1.Items) != 2 || !aws.ToBool(l1.IsTruncated) || aws.ToString(l1.NextMarker) == "" {
		t.Fatalf("page 1 = %+v", l1)
	}

	p2, err := c.ListInvalidations(ctx, &awscf.ListInvalidationsInput{DistributionId: id, Marker: l1.NextMarker})
	if err != nil || len(p2.InvalidationList.Items) != 1 {
		t.Fatalf("page 2: %v %+v", err, p2)
	}
}

func TestListDistributionsByPolicySDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	cp, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: &cftypes.CachePolicyConfig{
		Name: aws.String("cp"), MinTTL: aws.Int64(0), DefaultTTL: aws.Int64(10), MaxTTL: aws.Int64(100),
		ParametersInCacheKeyAndForwardedToOrigin: &cftypes.ParametersInCacheKeyAndForwardedToOrigin{
			EnableAcceptEncodingGzip: aws.Bool(false),
			CookiesConfig:            &cftypes.CachePolicyCookiesConfig{CookieBehavior: cftypes.CachePolicyCookieBehaviorNone},
			HeadersConfig:            &cftypes.CachePolicyHeadersConfig{HeaderBehavior: cftypes.CachePolicyHeaderBehaviorNone},
			QueryStringsConfig:       &cftypes.CachePolicyQueryStringsConfig{QueryStringBehavior: cftypes.CachePolicyQueryStringBehaviorNone},
		},
	}})
	if err != nil {
		t.Fatalf("CreateCachePolicy: %v", err)
	}

	cfg := sampleDistConfig("bp1", "d", false)
	cfg.DefaultCacheBehavior.ForwardedValues = nil
	cfg.DefaultCacheBehavior.CachePolicyId = cp.CachePolicy.Id

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if err != nil {
		t.Fatalf("CreateDistribution: %v", err)
	}

	by, err := c.ListDistributionsByCachePolicyId(ctx, &awscf.ListDistributionsByCachePolicyIdInput{CachePolicyId: cp.CachePolicy.Id})
	if err != nil || aws.ToInt32(by.DistributionIdList.Quantity) != 1 || by.DistributionIdList.Items[0] != aws.ToString(dist.Distribution.Id) {
		t.Fatalf("ByCachePolicyId: %v %+v", err, by)
	}

	none, err := c.ListDistributionsByCachePolicyId(ctx, &awscf.ListDistributionsByCachePolicyIdInput{CachePolicyId: aws.String("other")})
	if err != nil || aws.ToInt32(none.DistributionIdList.Quantity) != 0 {
		t.Fatalf("ByCachePolicyId(other): %v %+v", err, none)
	}

	_, err = c.ListDistributionsByOriginRequestPolicyId(ctx,
		&awscf.ListDistributionsByOriginRequestPolicyIdInput{OriginRequestPolicyId: aws.String("x")})
	if err != nil {
		t.Errorf("ByOriginRequestPolicyId: %v", err)
	}

	_, err = c.ListDistributionsByResponseHeadersPolicyId(ctx,
		&awscf.ListDistributionsByResponseHeadersPolicyIdInput{ResponseHeadersPolicyId: aws.String("x")})
	if err != nil {
		t.Errorf("ByResponseHeadersPolicyId: %v", err)
	}
}
