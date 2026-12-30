package s3_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	cloudemu "github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func putMetricsConfig(c *awss3.Client, bucket, id string, f types.MetricsFilter) error {
	_, err := c.PutBucketMetricsConfiguration(context.Background(), &awss3.PutBucketMetricsConfigurationInput{
		Bucket: aws.String(bucket), Id: aws.String(id), MetricsConfiguration: &types.MetricsConfiguration{Id: aws.String(id), Filter: f},
	})

	return err
}

func wantAPIError(t *testing.T, err error, code string) {
	t.Helper()

	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != code {
		t.Errorf("error = %v, want %s", err, code)
	}
}

func TestMetricsConfigFilters(t *testing.T) {
	c := newSDKClient(t)
	mustCreateBucket(t, c, "metrics-filters")

	tag := types.Tag{Key: aws.String("class"), Value: aws.String("blue")}
	arn := "arn:aws:s3:us-east-1:123456789012:accesspoint/ap"

	for id, f := range map[string]types.MetricsFilter{
		"prefix": &types.MetricsFilterMemberPrefix{Value: "docs/"},
		"tag":    &types.MetricsFilterMemberTag{Value: tag},
		"point":  &types.MetricsFilterMemberAccessPointArn{Value: arn},
		"and": &types.MetricsFilterMemberAnd{Value: types.MetricsAndOperator{
			Prefix: aws.String("docs/"), Tags: []types.Tag{tag}, AccessPointArn: aws.String(arn),
		}},
		"none": nil,
	} {
		t.Run(id, func(t *testing.T) {
			if err := putMetricsConfig(c, "metrics-filters", id, f); err != nil {
				t.Fatal(err)
			}

			got, err := c.GetBucketMetricsConfiguration(t.Context(), &awss3.GetBucketMetricsConfigurationInput{
				Bucket: aws.String("metrics-filters"), Id: aws.String(id),
			})
			if err != nil {
				t.Fatal(err)
			}

			if g, w := describeFilter(got.MetricsConfiguration.Filter), describeFilter(f); g != w {
				t.Errorf("filter = %s, want %s", g, w)
			}
		})
	}
}

func describeFilter(f types.MetricsFilter) string {
	switch f := f.(type) {
	case *types.MetricsFilterMemberPrefix:
		return "prefix " + f.Value
	case *types.MetricsFilterMemberTag:
		return "tag " + aws.ToString(f.Value.Key) + "=" + aws.ToString(f.Value.Value)
	case *types.MetricsFilterMemberAccessPointArn:
		return "point " + f.Value
	case *types.MetricsFilterMemberAnd:
		return fmt.Sprint("and ", aws.ToString(f.Value.Prefix), aws.ToString(f.Value.AccessPointArn), len(f.Value.Tags))
	default:
		return fmt.Sprintf("%T", f)
	}
}

func TestMetricsConfigErrors(t *testing.T) {
	c := newSDKClient(t)
	mustCreateBucket(t, c, "metrics-errors")

	_, err := c.GetBucketMetricsConfiguration(t.Context(), &awss3.GetBucketMetricsConfigurationInput{
		Bucket: aws.String("metrics-errors"), Id: aws.String("none"),
	})
	wantAPIError(t, err, "NoSuchConfiguration")

	_, err = c.DeleteBucketMetricsConfiguration(t.Context(), &awss3.DeleteBucketMetricsConfigurationInput{
		Bucket: aws.String("metrics-errors"), Id: aws.String("none"),
	})
	wantAPIError(t, err, "NoSuchConfiguration")

	wantAPIError(t, putMetricsConfig(c, "metrics-missing", "a", nil), "NoSuchBucket")
	wantAPIError(t, putMetricsConfig(c, "metrics-errors", "a b", nil), "InvalidArgument")
	wantAPIError(t, putMetricsConfig(c, "metrics-errors", "a", &types.MetricsFilterMemberAnd{
		Value: types.MetricsAndOperator{Prefix: aws.String("one-part")},
	}), "MalformedXML")
}

func TestMetricsConfigListPages(t *testing.T) {
	c := newSDKClient(t)
	mustCreateBucket(t, c, "metrics-pages")

	const total = 120

	for i := range total {
		if err := putMetricsConfig(c, "metrics-pages", fmt.Sprintf("id-%03d", i), nil); err != nil {
			t.Fatal(err)
		}
	}

	in := &awss3.ListBucketMetricsConfigurationsInput{Bucket: aws.String("metrics-pages")}
	seen, pages := 0, 0

	for more := true; more; pages++ {
		out, err := c.ListBucketMetricsConfigurations(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}

		seen += len(out.MetricsConfigurationList)
		in.ContinuationToken, more = out.NextContinuationToken, aws.ToBool(out.IsTruncated)
	}

	if seen != total || pages != 2 {
		t.Errorf("listed %d configurations in %d pages, want %d in 2", seen, pages, total)
	}
}

// TestMetricsConfigRequestMetrics sends requests through the server: each is
// counted once with its sizes, and so is one that is refused before it
// reaches the provider.
func TestMetricsConfigRequestMetrics(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3, CloudWatch: cloud.CloudWatch}))
	t.Cleanup(ts.Close)

	c := awss3.New(awss3.Options{
		BaseEndpoint: aws.String(ts.URL), Region: "us-east-1", UsePathStyle: true,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
		}),
	})
	mustCreateBucket(t, c, "metered")

	if err := putMetricsConfig(c, "metered", "docs", &types.MetricsFilterMemberPrefix{Value: "docs/"}); err != nil {
		t.Fatal(err)
	}

	b, k := aws.String("metered"), aws.String("docs/a")

	if _, err := c.PutObject(t.Context(), &awss3.PutObjectInput{Bucket: b, Key: k, Body: strings.NewReader("12345")}); err != nil {
		t.Fatal(err)
	}

	out, err := c.GetObject(t.Context(), &awss3.GetObjectInput{Bucket: b, Key: k})
	if err != nil {
		t.Fatal(err)
	}

	_, _ = io.Copy(io.Discard, out.Body)
	_ = out.Body.Close()

	// A copy into a bucket without a configuration counts for its source.
	mustCreateBucket(t, c, "unmetered")

	if _, err := c.CopyObject(t.Context(), &awss3.CopyObjectInput{
		Bucket: aws.String("unmetered"), Key: k, CopySource: aws.String("metered/docs/a"),
	}); err != nil {
		t.Fatal(err)
	}

	// A tagging document that does not parse never reaches the provider.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/metered/docs/a?tagging", strings.NewReader("<Tagging"))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a malformed tagging document answers %d", resp.StatusCode)
	}

	for name, want := range map[string]float64{
		"AllRequests": 3, "GetRequests": 2, "PutRequests": 2, "4xxErrors": 1, "5xxErrors": 0,
		"BytesUploaded": float64(len("12345") + len("<Tagging")),
	} {
		res, err := cloud.CloudWatch.GetMetricData(t.Context(), mondriver.GetMetricInput{
			Namespace: "AWS/S3", MetricName: name, Dimensions: map[string]string{"BucketName": "metered", "FilterId": "docs"},
			StartTime: time.Now().Add(-time.Hour), EndTime: time.Now().Add(time.Hour), Period: 7200, Stat: "Sum",
		})
		if err != nil {
			t.Fatal(err)
		}

		sum := 0.0
		for _, v := range res.Values {
			sum += v
		}

		if sum != want {
			t.Errorf("%s = %v, want %v", name, sum, want)
		}
	}
}
