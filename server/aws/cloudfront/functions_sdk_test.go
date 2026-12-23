package cloudfront_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
)

func fnConfig() *cftypes.FunctionConfig {
	return &cftypes.FunctionConfig{Comment: aws.String("cmt"), Runtime: cftypes.FunctionRuntimeCloudfrontJs20}
}

func TestFunctionLifecycleSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)
	code := []byte("function handler(event) { return event.request; }")

	created, err := c.CreateFunction(ctx, &awscf.CreateFunctionInput{Name: aws.String("fn"), FunctionConfig: fnConfig(), FunctionCode: code})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	md := created.FunctionSummary.FunctionMetadata
	if md.Stage != cftypes.FunctionStageDevelopment || aws.ToString(created.FunctionSummary.Status) != "UNPUBLISHED" ||
		aws.ToString(md.FunctionARN) == "" || aws.ToString(created.ETag) == "" {
		t.Errorf("created = %+v etag=%q", created.FunctionSummary, aws.ToString(created.ETag))
	}

	_, err = c.CreateFunction(ctx, &awscf.CreateFunctionInput{Name: aws.String("fn"), FunctionConfig: fnConfig(), FunctionCode: code})
	wantCode(t, err, "FunctionAlreadyExists")

	got, err := c.GetFunction(ctx, &awscf.GetFunctionInput{Name: aws.String("fn")})
	if err != nil || string(got.FunctionCode) != string(code) || aws.ToString(got.ETag) != aws.ToString(created.ETag) {
		t.Fatalf("GetFunction: %v code=%q", err, got.FunctionCode)
	}

	_, err = c.GetFunction(ctx, &awscf.GetFunctionInput{Name: aws.String("fn"), Stage: cftypes.FunctionStageLive})
	wantCode(t, err, "NoSuchFunctionExists")

	_, err = c.PublishFunction(ctx, &awscf.PublishFunctionInput{Name: aws.String("fn"), IfMatch: aws.String("stale")})
	wantCode(t, err, "PreconditionFailed")

	pub, err := c.PublishFunction(ctx, &awscf.PublishFunctionInput{Name: aws.String("fn"), IfMatch: created.ETag})
	if err != nil || pub.FunctionSummary.FunctionMetadata.Stage != cftypes.FunctionStageLive ||
		aws.ToString(pub.FunctionSummary.Status) != "UNASSOCIATED" {
		t.Fatalf("PublishFunction: %v %+v", err, pub)
	}

	desc, err := c.DescribeFunction(ctx, &awscf.DescribeFunctionInput{Name: aws.String("fn"), Stage: cftypes.FunctionStageLive})
	if err != nil || aws.ToString(desc.ETag) == "" {
		t.Fatalf("DescribeFunction live: %v", err)
	}

	newCode := []byte("function handler(event) { return event.request; } // v2")
	upd, err := c.UpdateFunction(ctx, &awscf.UpdateFunctionInput{
		Name: aws.String("fn"), IfMatch: created.ETag, FunctionConfig: fnConfig(), FunctionCode: newCode,
	})
	if err != nil {
		t.Fatalf("UpdateFunction: %v", err)
	}

	if aws.ToString(upd.ETag) == "" || aws.ToString(upd.ETag) == aws.ToString(created.ETag) {
		t.Errorf("UpdateFunction ETag (read from the ETtag header) = %q", aws.ToString(upd.ETag))
	}

	dev, err := c.GetFunction(ctx, &awscf.GetFunctionInput{Name: aws.String("fn")})
	if err != nil {
		t.Fatal(err)
	}

	if string(dev.FunctionCode) != string(newCode) {
		t.Errorf("dev code = %q", dev.FunctionCode)
	}

	list, err := c.ListFunctions(ctx, &awscf.ListFunctionsInput{})
	if err != nil || aws.ToInt32(list.FunctionList.Quantity) != 1 || aws.ToString(list.FunctionList.Items[0].Name) != "fn" {
		t.Fatalf("ListFunctions: %v %+v", err, list)
	}

	_, err = c.DeleteFunction(ctx, &awscf.DeleteFunctionInput{Name: aws.String("fn"), IfMatch: aws.String("stale")})
	wantCode(t, err, "PreconditionFailed")

	_, err = c.DeleteFunction(ctx, &awscf.DeleteFunctionInput{Name: aws.String("fn"), IfMatch: upd.ETag})
	if err != nil {
		t.Fatalf("DeleteFunction: %v", err)
	}

	_, err = c.DescribeFunction(ctx, &awscf.DescribeFunctionInput{Name: aws.String("fn")})
	wantCode(t, err, "NoSuchFunctionExists")
}

func TestFunctionErrorsSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	_, err := c.CreateFunction(ctx, &awscf.CreateFunctionInput{
		Name: aws.String("fn"), FunctionConfig: &cftypes.FunctionConfig{Comment: aws.String("c"), Runtime: "nodejs"}, FunctionCode: []byte("x"),
	})
	wantCode(t, err, "InvalidArgument")

	_, err = c.CreateFunction(ctx, &awscf.CreateFunctionInput{
		Name:           aws.String("fn"),
		FunctionConfig: &cftypes.FunctionConfig{Comment: aws.String("c"), Runtime: cftypes.FunctionRuntimeCloudfrontJs10}, FunctionCode: make([]byte, 10*1024+1),
	})
	wantCode(t, err, "FunctionSizeLimitExceeded")

	created, err := c.CreateFunction(ctx, &awscf.CreateFunctionInput{Name: aws.String("fn"), FunctionConfig: fnConfig(), FunctionCode: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.TestFunction(ctx, &awscf.TestFunctionInput{
		Name: aws.String("fn"), IfMatch: created.ETag, EventObject: []byte(`{"version":"1.0"}`),
	})
	wantCode(t, err, "TestFunctionFailed")

	_, err = c.TestFunction(ctx, &awscf.TestFunctionInput{Name: aws.String("fn"), IfMatch: aws.String("stale"), EventObject: []byte("{}")})
	wantCode(t, err, "PreconditionFailed")
}

func TestFunctionAssociationSDK(t *testing.T) {
	ctx := context.Background()
	c := newCloudFrontClient(t)

	fn, err := c.CreateFunction(ctx, &awscf.CreateFunctionInput{Name: aws.String("fn"), FunctionConfig: fnConfig(), FunctionCode: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}

	arn := fn.FunctionSummary.FunctionMetadata.FunctionARN

	cfg := sampleDistConfig("d1", "d", false)
	cfg.DefaultCacheBehavior.FunctionAssociations = &cftypes.FunctionAssociations{
		Quantity: aws.Int32(1),
		Items:    []cftypes.FunctionAssociation{{EventType: cftypes.EventTypeViewerRequest, FunctionARN: arn}},
	}

	_, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg})
	wantCode(t, err, "InvalidFunctionAssociation")

	if _, err = c.PublishFunction(ctx, &awscf.PublishFunctionInput{Name: aws.String("fn"), IfMatch: fn.ETag}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.CreateDistribution(ctx, &awscf.CreateDistributionInput{DistributionConfig: cfg}); err != nil {
		t.Fatalf("CreateDistribution: %v", err)
	}

	desc, err := c.DescribeFunction(ctx, &awscf.DescribeFunctionInput{Name: aws.String("fn")})
	if err != nil || aws.ToString(desc.FunctionSummary.Status) != "ASSOCIATED" {
		t.Fatalf("describe: %v %+v", err, desc)
	}

	_, err = c.DeleteFunction(ctx, &awscf.DeleteFunctionInput{Name: aws.String("fn"), IfMatch: desc.ETag})
	wantCode(t, err, "FunctionInUse")

	tags, err := c.ListTagsForResource(ctx, &awscf.ListTagsForResourceInput{Resource: arn})
	if err != nil || len(tags.Tags.Items) != 0 {
		t.Fatalf("ListTagsForResource(function): %v %+v", err, tags)
	}

	_, err = c.TagResource(ctx, &awscf.TagResourceInput{
		Resource: arn, Tags: &cftypes.Tags{Items: []cftypes.Tag{{Key: aws.String("k"), Value: aws.String("v")}}},
	})
	if err != nil {
		t.Fatalf("TagResource(function): %v", err)
	}

	tags, _ = c.ListTagsForResource(ctx, &awscf.ListTagsForResourceInput{Resource: arn})
	if len(tags.Tags.Items) != 1 {
		t.Errorf("function tags = %+v", tags.Tags.Items)
	}
}
