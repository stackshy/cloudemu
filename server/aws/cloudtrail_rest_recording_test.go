package aws_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsapigw "github.com/aws/aws-sdk-go-v2/service/apigateway"
	awscf "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	awsct "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	awsekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	awslambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	awsr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awss3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

type recordedEvent struct{ source, readOnly string }

// TestRecordsRESTManagementEvents pins that path-routed (REST) services reach
// CloudTrail LookupEvents with the real event name, source and read-only flag,
// and that S3 object operations and Lambda Invoke, which are data events,
// do not.
func TestRecordsRESTManagementEvents(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	cfg.BaseEndpoint = aws.String(ts.URL)

	s3c := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })
	must := func(what string, err error) {
		t.Helper()

		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	_, err = s3c.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("audited")})
	must("CreateBucket", err)
	_, err = s3c.PutBucketPolicy(ctx, &awss3.PutBucketPolicyInput{
		Bucket: aws.String("audited"),
		Policy: aws.String(`{"Version":"2012-10-17","Statement":[]}`),
	})
	must("PutBucketPolicy", err)
	_, err = s3c.PutBucketCors(ctx, &awss3.PutBucketCorsInput{
		Bucket: aws.String("audited"),
		CORSConfiguration: &awss3types.CORSConfiguration{CORSRules: []awss3types.CORSRule{{
			AllowedMethods: []string{"GET"}, AllowedOrigins: []string{"*"},
		}}},
	})
	must("PutBucketCors", err)
	_, err = s3c.DeleteBucketCors(ctx, &awss3.DeleteBucketCorsInput{Bucket: aws.String("audited")})
	must("DeleteBucketCors", err)
	_, err = s3c.PutBucketAccelerateConfiguration(ctx, &awss3.PutBucketAccelerateConfigurationInput{
		Bucket: aws.String("audited"), AccelerateConfiguration: &awss3types.AccelerateConfiguration{Status: awss3types.BucketAccelerateStatusEnabled},
	})
	must("PutBucketAccelerateConfiguration", err)
	_, err = s3c.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String("audited")})
	must("HeadBucket", err)
	_, err = s3c.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String("audited")})
	must("ListObjectsV2", err)
	_, err = s3c.ListObjectVersions(ctx, &awss3.ListObjectVersionsInput{Bucket: aws.String("audited")})
	must("ListObjectVersions", err)
	_, err = s3c.PutObject(ctx, &awss3.PutObjectInput{
		Bucket: aws.String("audited"), Key: aws.String("k"), Body: bytes.NewReader([]byte("x")),
	})
	must("PutObject", err)
	_, err = s3c.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("audited"), Key: aws.String("k")})
	must("GetObject", err)

	lam := awslambda.NewFromConfig(cfg)
	_, err = lam.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("audited-fn"),
		Role:         aws.String("arn:aws:iam::123456789012:role/r"),
		Runtime:      awslambdatypes.RuntimePython312,
		Handler:      aws.String("index.handler"),
		Code:         &awslambdatypes.FunctionCode{ZipFile: []byte("PK")},
	})
	must("CreateFunction", err)
	_, err = lam.GetFunction(ctx, &awslambda.GetFunctionInput{FunctionName: aws.String("audited-fn")})
	must("GetFunction", err)
	// The invoke outcome is irrelevant; only that it is not recorded.
	_, _ = lam.Invoke(ctx, &awslambda.InvokeInput{FunctionName: aws.String("audited-fn")})

	_, err = awsr53.NewFromConfig(cfg).CreateHostedZone(ctx, &awsr53.CreateHostedZoneInput{
		Name: aws.String("audited.example.com."), CallerReference: aws.String("ref-1"),
	})
	must("CreateHostedZone", err)

	_, err = awseks.NewFromConfig(cfg).CreateCluster(ctx, &awseks.CreateClusterInput{
		Name:               aws.String("audited-eks"),
		RoleArn:            aws.String("arn:aws:iam::123456789012:role/eks"),
		ResourcesVpcConfig: &awsekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-1"}},
	})
	must("CreateCluster", err)

	_, err = awsapigw.NewFromConfig(cfg).CreateRestApi(ctx, &awsapigw.CreateRestApiInput{Name: aws.String("audited-api")})
	must("CreateRestApi", err)

	_, err = awscf.NewFromConfig(cfg).ListDistributions(ctx, &awscf.ListDistributionsInput{})
	must("ListDistributions", err)

	out, err := awsct.NewFromConfig(cfg).LookupEvents(ctx, &awsct.LookupEventsInput{MaxResults: aws.Int32(50)})
	must("LookupEvents", err)

	got := map[string]recordedEvent{}

	for _, e := range out.Events {
		got[aws.ToString(e.EventName)] = recordedEvent{aws.ToString(e.EventSource), aws.ToString(e.ReadOnly)}
	}

	want := map[string]recordedEvent{
		"CreateBucket":               {"s3.amazonaws.com", "false"},
		"PutBucketPolicy":            {"s3.amazonaws.com", "false"},
		"PutBucketCors":              {"s3.amazonaws.com", "false"},
		"DeleteBucketCors":           {"s3.amazonaws.com", "false"},
		"PutAccelerateConfiguration": {"s3.amazonaws.com", "false"},
		"CreateFunction":             {"lambda.amazonaws.com", "false"},
		"GetFunction":                {"lambda.amazonaws.com", "true"},
		"CreateHostedZone":           {"route53.amazonaws.com", "false"},
		"CreateCluster":              {"eks.amazonaws.com", "false"},
		"CreateRestApi":              {"apigateway.amazonaws.com", "false"},
		"ListDistributions":          {"cloudfront.amazonaws.com", "true"},
	}

	for name, w := range want {
		if g, ok := got[name]; !ok || g != w {
			t.Errorf("%s = %+v (recorded %v), want %+v", name, g, ok, w)
		}
	}

	for _, data := range []string{"PutObject", "GetObject", "Invoke", "HeadBucket", "ListObjects", "ListObjectsV2", "ListObjectVersions"} {
		if _, ok := got[data]; ok {
			t.Errorf("data event %s must not appear in management event history", data)
		}
	}
}
