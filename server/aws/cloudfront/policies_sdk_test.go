package cloudfront_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
)

const (
	managedCachingOptimized = "658327ea-f89d-4fab-a63d-7e88639e58f6"
	managedCachingDisabled  = "4135ea2d-6df8-44a3-9df3-4b5a84be39ad"
	managedAllViewer        = "216adef6-5c7f-47e4-b989-5492eafa07d3"
	managedCORSS3Origin     = "88a5eaf4-2fd4-4709-b370-b4c650ea3fcf"
	managedSimpleCORS       = "60669652-455b-4ae9-85a4-c4c02393f86c"
)

func cachePolicyConfig(name string, minTTL, defTTL, maxTTL int64) *cftypes.CachePolicyConfig {
	return &cftypes.CachePolicyConfig{
		Name:       aws.String(name),
		Comment:    aws.String("test policy"),
		MinTTL:     aws.Int64(minTTL),
		DefaultTTL: aws.Int64(defTTL),
		MaxTTL:     aws.Int64(maxTTL),
		ParametersInCacheKeyAndForwardedToOrigin: &cftypes.ParametersInCacheKeyAndForwardedToOrigin{
			EnableAcceptEncodingGzip:   aws.Bool(true),
			EnableAcceptEncodingBrotli: aws.Bool(true),
			HeadersConfig: &cftypes.CachePolicyHeadersConfig{
				HeaderBehavior: cftypes.CachePolicyHeaderBehaviorWhitelist,
				Headers:        &cftypes.Headers{Quantity: aws.Int32(1), Items: []string{"X-Tenant"}},
			},
			CookiesConfig: &cftypes.CachePolicyCookiesConfig{CookieBehavior: cftypes.CachePolicyCookieBehaviorNone},
			QueryStringsConfig: &cftypes.CachePolicyQueryStringsConfig{
				QueryStringBehavior: cftypes.CachePolicyQueryStringBehaviorAll,
			},
		},
	}
}

func originRequestPolicyConfig(name string) *cftypes.OriginRequestPolicyConfig {
	return &cftypes.OriginRequestPolicyConfig{
		Name:    aws.String(name),
		Comment: aws.String("forward tenant"),
		HeadersConfig: &cftypes.OriginRequestPolicyHeadersConfig{
			HeaderBehavior: cftypes.OriginRequestPolicyHeaderBehaviorWhitelist,
			Headers:        &cftypes.Headers{Quantity: aws.Int32(2), Items: []string{"Origin", "X-Tenant"}},
		},
		CookiesConfig:      &cftypes.OriginRequestPolicyCookiesConfig{CookieBehavior: cftypes.OriginRequestPolicyCookieBehaviorAll},
		QueryStringsConfig: &cftypes.OriginRequestPolicyQueryStringsConfig{QueryStringBehavior: cftypes.OriginRequestPolicyQueryStringBehaviorNone},
	}
}

func responseHeadersPolicyConfig(name string) *cftypes.ResponseHeadersPolicyConfig {
	return &cftypes.ResponseHeadersPolicyConfig{
		Name:    aws.String(name),
		Comment: aws.String("security"),
		CorsConfig: &cftypes.ResponseHeadersPolicyCorsConfig{
			AccessControlAllowCredentials: aws.Bool(false),
			AccessControlAllowHeaders:     &cftypes.ResponseHeadersPolicyAccessControlAllowHeaders{Quantity: aws.Int32(1), Items: []string{"*"}},
			AccessControlAllowMethods: &cftypes.ResponseHeadersPolicyAccessControlAllowMethods{
				Quantity: aws.Int32(2),
				Items: []cftypes.ResponseHeadersPolicyAccessControlAllowMethodsValues{
					cftypes.ResponseHeadersPolicyAccessControlAllowMethodsValuesGet,
					cftypes.ResponseHeadersPolicyAccessControlAllowMethodsValuesHead,
				},
			},
			AccessControlAllowOrigins: &cftypes.ResponseHeadersPolicyAccessControlAllowOrigins{
				Quantity: aws.Int32(1), Items: []string{"https://example.com"},
			},
			OriginOverride: aws.Bool(true),
		},
		SecurityHeadersConfig: &cftypes.ResponseHeadersPolicySecurityHeadersConfig{
			ContentTypeOptions: &cftypes.ResponseHeadersPolicyContentTypeOptions{Override: aws.Bool(true)},
			FrameOptions: &cftypes.ResponseHeadersPolicyFrameOptions{
				FrameOption: cftypes.FrameOptionsListDeny, Override: aws.Bool(true),
			},
		},
	}
}

func TestCachePolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig("tenant", 1, 60, 3600)})
	if err != nil {
		t.Fatalf("CreateCachePolicy: %v", err)
	}

	id := aws.ToString(created.CachePolicy.Id)
	if len(id) != 36 || aws.ToString(created.ETag) == "" || aws.ToString(created.Location) == "" {
		t.Errorf("create: id %q etag %q location %q", id, aws.ToString(created.ETag), aws.ToString(created.Location))
	}

	got, err := c.GetCachePolicy(ctx, &awscf.GetCachePolicyInput{Id: aws.String(id)})
	if err != nil {
		t.Fatalf("GetCachePolicy: %v", err)
	}

	cfg := got.CachePolicy.CachePolicyConfig
	params := cfg.ParametersInCacheKeyAndForwardedToOrigin

	if aws.ToString(cfg.Name) != "tenant" || aws.ToInt64(cfg.MinTTL) != 1 || aws.ToInt64(cfg.DefaultTTL) != 60 ||
		aws.ToInt64(cfg.MaxTTL) != 3600 || !aws.ToBool(params.EnableAcceptEncodingBrotli) ||
		params.HeadersConfig.HeaderBehavior != cftypes.CachePolicyHeaderBehaviorWhitelist ||
		len(params.HeadersConfig.Headers.Items) != 1 || params.HeadersConfig.Headers.Items[0] != "X-Tenant" ||
		params.QueryStringsConfig.QueryStringBehavior != cftypes.CachePolicyQueryStringBehaviorAll {
		t.Errorf("config not round-tripped: %+v %+v", cfg, params)
	}

	gc, err := c.GetCachePolicyConfig(ctx, &awscf.GetCachePolicyConfigInput{Id: aws.String(id)})
	if err != nil {
		t.Fatalf("GetCachePolicyConfig: %v", err)
	}

	if aws.ToString(gc.ETag) != aws.ToString(got.ETag) || aws.ToString(gc.CachePolicyConfig.Name) != "tenant" {
		t.Errorf("config read mismatch")
	}

	upd, err := c.UpdateCachePolicy(ctx, &awscf.UpdateCachePolicyInput{
		Id: aws.String(id), IfMatch: gc.ETag, CachePolicyConfig: cachePolicyConfig("tenant", 5, 120, 7200),
	})
	if err != nil {
		t.Fatalf("UpdateCachePolicy: %v", err)
	}

	if aws.ToString(upd.ETag) == aws.ToString(gc.ETag) || aws.ToInt64(upd.CachePolicy.CachePolicyConfig.DefaultTTL) != 120 {
		t.Errorf("update not applied / ETag not rotated: %+v", upd.CachePolicy.CachePolicyConfig)
	}

	if _, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: aws.String(id), IfMatch: upd.ETag}); err != nil {
		t.Fatalf("DeleteCachePolicy: %v", err)
	}

	_, err = c.GetCachePolicy(ctx, &awscf.GetCachePolicyInput{Id: aws.String(id)})
	if code := apiErrorCode(t, err); code != "NoSuchCachePolicy" {
		t.Errorf("get after delete = %q, want NoSuchCachePolicy", code)
	}
}

func TestCachePolicyDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	cfg := cachePolicyConfig("defaults", 0, 0, 0)
	cfg.DefaultTTL, cfg.MaxTTL = nil, nil

	out, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cfg})
	if err != nil {
		t.Fatalf("create with omitted TTLs: %v", err)
	}

	if got := out.CachePolicy.CachePolicyConfig; aws.ToInt64(got.DefaultTTL) != 86400 || aws.ToInt64(got.MaxTTL) != 31536000 {
		t.Errorf("TTL defaults = %d/%d, want 86400/31536000", aws.ToInt64(got.DefaultTTL), aws.ToInt64(got.MaxTTL))
	}

	bad := map[string]*cftypes.CachePolicyConfig{
		"min above default": cachePolicyConfig("b1", 100, 50, 200),
		"default above max": cachePolicyConfig("b2", 0, 300, 200),
		"negative":          cachePolicyConfig("b3", -1, 0, 0),
	}

	for name, cfg := range bad {
		_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cfg})
		if code := apiErrorCode(t, err); code != "InvalidArgument" {
			t.Errorf("%s = %q, want InvalidArgument", name, code)
		}
	}

	noName := cachePolicyConfig("", 0, 0, 0)
	_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: noName})
	if code := apiErrorCode(t, err); code != "InvalidArgument" {
		t.Errorf("empty name = %q, want InvalidArgument", code)
	}

	wrongQty := cachePolicyConfig("qty", 0, 0, 0)
	wrongQty.ParametersInCacheKeyAndForwardedToOrigin.HeadersConfig.Headers.Quantity = aws.Int32(3)

	_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: wrongQty})
	if code := apiErrorCode(t, err); code != "InconsistentQuantities" {
		t.Errorf("wrong quantity = %q, want InconsistentQuantities", code)
	}

	badBehavior := cachePolicyConfig("beh", 0, 0, 0)
	badBehavior.ParametersInCacheKeyAndForwardedToOrigin.HeadersConfig.HeaderBehavior = "everything"

	_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: badBehavior})
	if code := apiErrorCode(t, err); code != "InvalidArgument" {
		t.Errorf("bad behavior = %q, want InvalidArgument", code)
	}
}

func TestCachePolicyETagAndNameGuards(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig("guarded", 0, 10, 20)})
	if err != nil {
		t.Fatal(err)
	}

	id := created.CachePolicy.Id
	cfg := cachePolicyConfig("guarded", 0, 10, 30)

	_, err = c.UpdateCachePolicy(ctx, &awscf.UpdateCachePolicyInput{Id: id, IfMatch: aws.String("STALE0000000"), CachePolicyConfig: cfg})
	if code := apiErrorCode(t, err); code != "PreconditionFailed" {
		t.Errorf("update stale = %q", code)
	}

	_, err = c.UpdateCachePolicy(ctx, &awscf.UpdateCachePolicyInput{Id: id, CachePolicyConfig: cfg})
	if code := apiErrorCode(t, err); code != "InvalidIfMatchVersion" {
		t.Errorf("update without If-Match = %q", code)
	}

	_, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: id, IfMatch: aws.String("STALE0000000")})
	if code := apiErrorCode(t, err); code != "PreconditionFailed" {
		t.Errorf("delete stale = %q", code)
	}

	_, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: id})
	if code := apiErrorCode(t, err); code != "InvalidIfMatchVersion" {
		t.Errorf("delete without If-Match = %q", code)
	}

	_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig("guarded", 0, 10, 20)})
	if code := apiErrorCode(t, err); code != "CachePolicyAlreadyExists" {
		t.Errorf("duplicate name = %q", code)
	}

	_, err = c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig("Managed-CachingOptimized", 0, 10, 20)})
	if code := apiErrorCode(t, err); code != "CachePolicyAlreadyExists" {
		t.Errorf("managed name = %q", code)
	}

	missing := aws.String("00000000-0000-4000-8000-000000000000")

	_, err = c.UpdateCachePolicy(ctx, &awscf.UpdateCachePolicyInput{Id: missing, IfMatch: aws.String("X"), CachePolicyConfig: cfg})
	if code := apiErrorCode(t, err); code != "NoSuchCachePolicy" {
		t.Errorf("update missing = %q", code)
	}

	_, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: missing, IfMatch: aws.String("X")})
	if code := apiErrorCode(t, err); code != "NoSuchCachePolicy" {
		t.Errorf("delete missing = %q", code)
	}
}

func TestManagedPolicies(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	opt, err := c.GetCachePolicy(ctx, &awscf.GetCachePolicyInput{Id: aws.String(managedCachingOptimized)})
	if err != nil {
		t.Fatalf("GetCachePolicy managed: %v", err)
	}

	cfg := opt.CachePolicy.CachePolicyConfig
	if aws.ToString(cfg.Name) != "Managed-CachingOptimized" || aws.ToInt64(cfg.MinTTL) != 1 ||
		aws.ToInt64(cfg.DefaultTTL) != 86400 || aws.ToInt64(cfg.MaxTTL) != 31536000 ||
		!aws.ToBool(cfg.ParametersInCacheKeyAndForwardedToOrigin.EnableAcceptEncodingGzip) ||
		aws.ToString(opt.ETag) == "" {
		t.Errorf("CachingOptimized config: %+v", cfg)
	}

	dis, err := c.GetCachePolicy(ctx, &awscf.GetCachePolicyInput{Id: aws.String(managedCachingDisabled)})
	if err != nil || aws.ToInt64(dis.CachePolicy.CachePolicyConfig.MaxTTL) != 0 {
		t.Fatalf("CachingDisabled: %v %+v", err, dis)
	}

	av, err := c.GetOriginRequestPolicy(ctx, &awscf.GetOriginRequestPolicyInput{Id: aws.String(managedAllViewer)})
	if err != nil || av.OriginRequestPolicy.OriginRequestPolicyConfig.HeadersConfig.HeaderBehavior != cftypes.OriginRequestPolicyHeaderBehaviorAllViewer {
		t.Fatalf("AllViewer: %v %+v", err, av)
	}

	s3, err := c.GetOriginRequestPolicy(ctx, &awscf.GetOriginRequestPolicyInput{Id: aws.String(managedCORSS3Origin)})
	if err != nil || len(s3.OriginRequestPolicy.OriginRequestPolicyConfig.HeadersConfig.Headers.Items) != 3 {
		t.Fatalf("CORS-S3Origin: %v %+v", err, s3)
	}

	simple, err := c.GetResponseHeadersPolicy(ctx, &awscf.GetResponseHeadersPolicyInput{Id: aws.String(managedSimpleCORS)})
	if err != nil || aws.ToString(simple.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.Name) != "Managed-SimpleCORS" {
		t.Fatalf("SimpleCORS: %v %+v", err, simple)
	}

	_, err = c.UpdateCachePolicy(ctx, &awscf.UpdateCachePolicyInput{
		Id: aws.String(managedCachingOptimized), IfMatch: opt.ETag, CachePolicyConfig: cachePolicyConfig("x", 0, 1, 2),
	})
	if code := apiErrorCode(t, err); code != "IllegalUpdate" {
		t.Errorf("update managed = %q, want IllegalUpdate", code)
	}

	_, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: aws.String(managedCachingOptimized), IfMatch: opt.ETag})
	if code := apiErrorCode(t, err); code != "IllegalDelete" {
		t.Errorf("delete managed = %q, want IllegalDelete", code)
	}

	// A managed id of the wrong kind is not found.
	_, err = c.GetOriginRequestPolicy(ctx, &awscf.GetOriginRequestPolicyInput{Id: aws.String(managedCachingOptimized)})
	if code := apiErrorCode(t, err); code != "NoSuchOriginRequestPolicy" {
		t.Errorf("cache policy id as origin request policy = %q", code)
	}
}

func TestPolicyListTypeFilterAndPaging(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	var custom []string

	for i := range 3 {
		out, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig(fmt.Sprintf("p%d", i), 0, 1, 2)})
		if err != nil {
			t.Fatal(err)
		}

		custom = append(custom, aws.ToString(out.CachePolicy.Id))
	}

	listIDs := func(typ cftypes.CachePolicyType) (ids []string, types map[string]cftypes.CachePolicyType) {
		types = map[string]cftypes.CachePolicyType{}

		var marker *string

		for {
			out, err := c.ListCachePolicies(ctx, &awscf.ListCachePoliciesInput{Type: typ, Marker: marker, MaxItems: aws.Int32(4)})
			if err != nil {
				t.Fatalf("ListCachePolicies(%q): %v", typ, err)
			}

			for _, s := range out.CachePolicyList.Items {
				ids = append(ids, aws.ToString(s.CachePolicy.Id))
				types[aws.ToString(s.CachePolicy.Id)] = s.Type
			}

			if marker = out.CachePolicyList.NextMarker; marker == nil {
				return ids, types
			}
		}
	}

	customIDs, _ := listIDs(cftypes.CachePolicyTypeCustom)
	if fmt.Sprint(customIDs) != fmt.Sprint(custom) {
		t.Errorf("custom list = %v, want %v", customIDs, custom)
	}

	managedIDs, mt := listIDs(cftypes.CachePolicyTypeManaged)
	if len(managedIDs) < 6 || mt[managedCachingOptimized] != cftypes.CachePolicyTypeManaged {
		t.Errorf("managed list = %v", managedIDs)
	}

	allIDs, at := listIDs("")
	if len(allIDs) != len(managedIDs)+3 || at[custom[0]] != cftypes.CachePolicyTypeCustom {
		t.Errorf("all list = %d ids, want %d", len(allIDs), len(managedIDs)+3)
	}

	_, err := c.ListCachePolicies(ctx, &awscf.ListCachePoliciesInput{Type: "bogus"})
	if code := apiErrorCode(t, err); code != "InvalidArgument" {
		t.Errorf("bad Type = %q, want InvalidArgument", code)
	}
}

func TestOriginRequestPolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created, err := c.CreateOriginRequestPolicy(ctx, &awscf.CreateOriginRequestPolicyInput{
		OriginRequestPolicyConfig: originRequestPolicyConfig("fwd"),
	})
	if err != nil {
		t.Fatalf("CreateOriginRequestPolicy: %v", err)
	}

	id := created.OriginRequestPolicy.Id

	got, err := c.GetOriginRequestPolicyConfig(ctx, &awscf.GetOriginRequestPolicyConfigInput{Id: id})
	if err != nil {
		t.Fatal(err)
	}

	cfg := got.OriginRequestPolicyConfig
	if cfg.HeadersConfig.HeaderBehavior != cftypes.OriginRequestPolicyHeaderBehaviorWhitelist ||
		len(cfg.HeadersConfig.Headers.Items) != 2 || cfg.CookiesConfig.CookieBehavior != cftypes.OriginRequestPolicyCookieBehaviorAll ||
		cfg.QueryStringsConfig.QueryStringBehavior != cftypes.OriginRequestPolicyQueryStringBehaviorNone {
		t.Errorf("round trip: %+v", cfg)
	}

	updCfg := originRequestPolicyConfig("fwd")
	updCfg.CookiesConfig.CookieBehavior = cftypes.OriginRequestPolicyCookieBehaviorNone

	upd, err := c.UpdateOriginRequestPolicy(ctx, &awscf.UpdateOriginRequestPolicyInput{
		Id: id, IfMatch: got.ETag, OriginRequestPolicyConfig: updCfg,
	})
	if err != nil || upd.OriginRequestPolicy.OriginRequestPolicyConfig.CookiesConfig.CookieBehavior != cftypes.OriginRequestPolicyCookieBehaviorNone {
		t.Fatalf("update: %v %+v", err, upd)
	}

	_, err = c.CreateOriginRequestPolicy(ctx, &awscf.CreateOriginRequestPolicyInput{OriginRequestPolicyConfig: originRequestPolicyConfig("fwd")})
	if code := apiErrorCode(t, err); code != "OriginRequestPolicyAlreadyExists" {
		t.Errorf("duplicate = %q", code)
	}

	_, err = c.UpdateOriginRequestPolicy(ctx, &awscf.UpdateOriginRequestPolicyInput{
		Id: id, IfMatch: aws.String("STALE0000000"), OriginRequestPolicyConfig: updCfg,
	})
	if code := apiErrorCode(t, err); code != "PreconditionFailed" {
		t.Errorf("stale update = %q", code)
	}

	whitelistEmpty := originRequestPolicyConfig("empty-list")
	whitelistEmpty.HeadersConfig.Headers = nil

	_, err = c.CreateOriginRequestPolicy(ctx, &awscf.CreateOriginRequestPolicyInput{OriginRequestPolicyConfig: whitelistEmpty})
	if code := apiErrorCode(t, err); code != "InvalidArgument" {
		t.Errorf("whitelist without headers = %q, want InvalidArgument", code)
	}

	types, err := c.ListOriginRequestPolicies(ctx, &awscf.ListOriginRequestPoliciesInput{Type: cftypes.OriginRequestPolicyTypeCustom})
	if err != nil || len(types.OriginRequestPolicyList.Items) != 1 {
		t.Fatalf("list custom: %v %+v", err, types)
	}

	managed, err := c.ListOriginRequestPolicies(ctx, &awscf.ListOriginRequestPoliciesInput{Type: cftypes.OriginRequestPolicyTypeManaged})
	if err != nil || len(managed.OriginRequestPolicyList.Items) < 8 {
		t.Fatalf("list managed: %v %+v", err, managed)
	}

	if _, err = c.DeleteOriginRequestPolicy(ctx, &awscf.DeleteOriginRequestPolicyInput{Id: id, IfMatch: upd.ETag}); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = c.GetOriginRequestPolicy(ctx, &awscf.GetOriginRequestPolicyInput{Id: id})
	if code := apiErrorCode(t, err); code != "NoSuchOriginRequestPolicy" {
		t.Errorf("get after delete = %q", code)
	}
}

func TestResponseHeadersPolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	created, err := c.CreateResponseHeadersPolicy(ctx, &awscf.CreateResponseHeadersPolicyInput{
		ResponseHeadersPolicyConfig: responseHeadersPolicyConfig("sec"),
	})
	if err != nil {
		t.Fatalf("CreateResponseHeadersPolicy: %v", err)
	}

	id := created.ResponseHeadersPolicy.Id

	got, err := c.GetResponseHeadersPolicyConfig(ctx, &awscf.GetResponseHeadersPolicyConfigInput{Id: id})
	if err != nil {
		t.Fatal(err)
	}

	cfg := got.ResponseHeadersPolicyConfig
	if aws.ToString(cfg.Name) != "sec" || cfg.CorsConfig.AccessControlAllowOrigins.Items[0] != "https://example.com" ||
		!aws.ToBool(cfg.CorsConfig.OriginOverride) || cfg.SecurityHeadersConfig.FrameOptions.FrameOption != cftypes.FrameOptionsListDeny {
		t.Errorf("round trip: %+v", cfg)
	}

	updCfg := responseHeadersPolicyConfig("sec")
	updCfg.SecurityHeadersConfig.FrameOptions.FrameOption = cftypes.FrameOptionsListSameorigin

	upd, err := c.UpdateResponseHeadersPolicy(ctx, &awscf.UpdateResponseHeadersPolicyInput{
		Id: id, IfMatch: got.ETag, ResponseHeadersPolicyConfig: updCfg,
	})
	if err != nil || upd.ResponseHeadersPolicy.ResponseHeadersPolicyConfig.SecurityHeadersConfig.FrameOptions.FrameOption != cftypes.FrameOptionsListSameorigin {
		t.Fatalf("update: %v %+v", err, upd)
	}

	_, err = c.CreateResponseHeadersPolicy(ctx, &awscf.CreateResponseHeadersPolicyInput{ResponseHeadersPolicyConfig: responseHeadersPolicyConfig("sec")})
	if code := apiErrorCode(t, err); code != "ResponseHeadersPolicyAlreadyExists" {
		t.Errorf("duplicate = %q", code)
	}

	badQty := responseHeadersPolicyConfig("badqty")
	badQty.CorsConfig.AccessControlAllowOrigins.Quantity = aws.Int32(4)

	_, err = c.CreateResponseHeadersPolicy(ctx, &awscf.CreateResponseHeadersPolicyInput{ResponseHeadersPolicyConfig: badQty})
	if code := apiErrorCode(t, err); code != "InconsistentQuantities" {
		t.Errorf("bad quantity = %q", code)
	}

	list, err := c.ListResponseHeadersPolicies(ctx, &awscf.ListResponseHeadersPoliciesInput{Type: cftypes.ResponseHeadersPolicyTypeCustom})
	if err != nil || len(list.ResponseHeadersPolicyList.Items) != 1 {
		t.Fatalf("list custom: %v %+v", err, list)
	}

	if _, err = c.DeleteResponseHeadersPolicy(ctx, &awscf.DeleteResponseHeadersPolicyInput{Id: id, IfMatch: upd.ETag}); err != nil {
		t.Fatalf("delete: %v", err)
	}

	_, err = c.GetResponseHeadersPolicy(ctx, &awscf.GetResponseHeadersPolicyInput{Id: id})
	if code := apiErrorCode(t, err); code != "NoSuchResponseHeadersPolicy" {
		t.Errorf("get after delete = %q", code)
	}
}

func policyDistConfig(ref string, enabled bool, cache, origin, response string) *cftypes.DistributionConfig {
	cfg := sampleDistConfig(ref, "policy dist", enabled)
	b := cfg.DefaultCacheBehavior
	b.ForwardedValues, b.MinTTL = nil, nil
	b.CachePolicyId = aws.String(cache)

	if origin != "" {
		b.OriginRequestPolicyId = aws.String(origin)
	}

	if response != "" {
		b.ResponseHeadersPolicyId = aws.String(response)
	}

	cfg.CacheBehaviors = &cftypes.CacheBehaviors{
		Quantity: aws.Int32(1),
		Items: []cftypes.CacheBehavior{{
			PathPattern:             aws.String("/api/*"),
			TargetOriginId:          aws.String("s3-origin"),
			ViewerProtocolPolicy:    cftypes.ViewerProtocolPolicyAllowAll,
			CachePolicyId:           aws.String(cache),
			OriginRequestPolicyId:   optStr(origin),
			ResponseHeadersPolicyId: optStr(response),
		}},
	}

	return cfg
}

func TestPoliciesInUseByDistribution(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	cp, err := c.CreateCachePolicy(ctx, &awscf.CreateCachePolicyInput{CachePolicyConfig: cachePolicyConfig("used", 0, 1, 2)})
	if err != nil {
		t.Fatal(err)
	}

	op, err := c.CreateOriginRequestPolicy(ctx, &awscf.CreateOriginRequestPolicyInput{OriginRequestPolicyConfig: originRequestPolicyConfig("used")})
	if err != nil {
		t.Fatal(err)
	}

	rp, err := c.CreateResponseHeadersPolicy(ctx, &awscf.CreateResponseHeadersPolicyInput{ResponseHeadersPolicyConfig: responseHeadersPolicyConfig("used")})
	if err != nil {
		t.Fatal(err)
	}

	// The default behavior uses managed policies; only the ordered behavior uses
	// the custom ones, so the reference check must read CacheBehaviors too.
	cfg := policyDistConfig("pol-dist", true, managedCachingOptimized, managedAllViewer, managedSimpleCORS)
	cfg.CacheBehaviors.Items[0].CachePolicyId = cp.CachePolicy.Id
	cfg.CacheBehaviors.Items[0].OriginRequestPolicyId = op.OriginRequestPolicy.Id
	cfg.CacheBehaviors.Items[0].ResponseHeadersPolicyId = rp.ResponseHeadersPolicy.Id

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if err != nil {
		t.Fatalf("CreateDistribution with policies: %v", err)
	}

	back, err := c.GetDistributionConfig(ctx, &awscf.GetDistributionConfigInput{Id: dist.Distribution.Id})
	if err != nil {
		t.Fatal(err)
	}

	if aws.ToString(back.DistributionConfig.DefaultCacheBehavior.CachePolicyId) != managedCachingOptimized ||
		aws.ToString(back.DistributionConfig.CacheBehaviors.Items[0].ResponseHeadersPolicyId) != aws.ToString(rp.ResponseHeadersPolicy.Id) {
		t.Errorf("policy ids not round-tripped: %+v", back.DistributionConfig.DefaultCacheBehavior)
	}

	_, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: cp.CachePolicy.Id, IfMatch: cp.ETag})
	if code := apiErrorCode(t, err); code != "CachePolicyInUse" {
		t.Errorf("delete in-use cache policy = %q, want CachePolicyInUse", code)
	}

	_, err = c.DeleteOriginRequestPolicy(ctx, &awscf.DeleteOriginRequestPolicyInput{Id: op.OriginRequestPolicy.Id, IfMatch: op.ETag})
	if code := apiErrorCode(t, err); code != "OriginRequestPolicyInUse" {
		t.Errorf("delete in-use origin request policy = %q, want OriginRequestPolicyInUse", code)
	}

	_, err = c.DeleteResponseHeadersPolicy(ctx, &awscf.DeleteResponseHeadersPolicyInput{Id: rp.ResponseHeadersPolicy.Id, IfMatch: rp.ETag})
	if code := apiErrorCode(t, err); code != "ResponseHeadersPolicyInUse" {
		t.Errorf("delete in-use response headers policy = %q, want ResponseHeadersPolicyInUse", code)
	}

	// Drop the ordered behavior's references, then the policies can go.
	freed := policyDistConfig("pol-dist", false, managedCachingOptimized, managedAllViewer, managedSimpleCORS)
	freed.CacheBehaviors = &cftypes.CacheBehaviors{Quantity: aws.Int32(0)}

	upd, err := c.UpdateDistribution(ctx, &awscf.UpdateDistributionInput{
		Id: dist.Distribution.Id, IfMatch: dist.ETag, DistributionConfig: freed,
	})
	if err != nil {
		t.Fatalf("UpdateDistribution: %v", err)
	}

	if _, err = c.DeleteCachePolicy(ctx, &awscf.DeleteCachePolicyInput{Id: cp.CachePolicy.Id, IfMatch: cp.ETag}); err != nil {
		t.Errorf("delete cache policy after release: %v", err)
	}

	if _, err = c.DeleteOriginRequestPolicy(ctx, &awscf.DeleteOriginRequestPolicyInput{Id: op.OriginRequestPolicy.Id, IfMatch: op.ETag}); err != nil {
		t.Errorf("delete origin request policy after release: %v", err)
	}

	if _, err = c.DeleteResponseHeadersPolicy(ctx, &awscf.DeleteResponseHeadersPolicyInput{
		Id: rp.ResponseHeadersPolicy.Id, IfMatch: rp.ETag,
	}); err != nil {
		t.Errorf("delete response headers policy after release: %v", err)
	}

	if _, err = c.DeleteDistribution(ctx, &awscf.DeleteDistributionInput{Id: dist.Distribution.Id, IfMatch: upd.ETag}); err != nil {
		t.Fatalf("DeleteDistribution: %v", err)
	}
}

func TestDistributionWithUnknownPolicies(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	const missing = "00000000-0000-4000-8000-000000000000"

	cases := []struct {
		name, cache, origin, response, code string
	}{
		{"cache", missing, "", "", "NoSuchCachePolicy"},
		{"origin request", managedCachingOptimized, missing, "", "NoSuchOriginRequestPolicy"},
		{"response headers", managedCachingOptimized, "", missing, "NoSuchResponseHeadersPolicy"},
		{"cache id used as origin request", managedCachingOptimized, managedCachingOptimized, "", "NoSuchOriginRequestPolicy"},
	}

	for i, tc := range cases {
		cfg := policyDistConfig(fmt.Sprintf("unknown-%d", i), true, tc.cache, tc.origin, tc.response)
		cfg.CacheBehaviors = &cftypes.CacheBehaviors{Quantity: aws.Int32(0)}

		_, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
		if code := apiErrorCode(t, err); code != tc.code {
			t.Errorf("%s: create = %q, want %s", tc.name, code, tc.code)
		}
	}

	// An ordered behavior is validated too, and so is an update.
	cfg := policyDistConfig("unknown-ordered", true, managedCachingOptimized, "", "")
	cfg.CacheBehaviors.Items[0].CachePolicyId = aws.String(missing)
	cfg.CacheBehaviors.Items[0].OriginRequestPolicyId = nil
	cfg.CacheBehaviors.Items[0].ResponseHeadersPolicyId = nil

	_, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	if code := apiErrorCode(t, err); code != "NoSuchCachePolicy" {
		t.Errorf("ordered behavior: create = %q, want NoSuchCachePolicy", code)
	}

	ok := policyDistConfig("update-unknown", true, managedCachingDisabled, "", "")
	ok.CacheBehaviors = &cftypes.CacheBehaviors{Quantity: aws.Int32(0)}

	dist, err := c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: ok})
	if err != nil {
		t.Fatalf("create with managed policy: %v", err)
	}

	bad := policyDistConfig("update-unknown", true, missing, "", "")
	bad.CacheBehaviors = &cftypes.CacheBehaviors{Quantity: aws.Int32(0)}

	_, err = c.UpdateDistribution(ctx, &awscf.UpdateDistributionInput{Id: dist.Distribution.Id, IfMatch: dist.ETag, DistributionConfig: bad})
	if code := apiErrorCode(t, err); code != "NoSuchCachePolicy" {
		t.Errorf("update with unknown policy = %q, want NoSuchCachePolicy", code)
	}
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}

	return aws.String(s)
}
