//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// serveLatencyFlag is the --latency the rows pass, and the least time every
// call must take.
const serveLatencyFlag = 50 * time.Millisecond

// TestServeLatency holds the --latency rows: every answer serve sends is
// delayed, including the ones that reach no service.
func TestServeLatency(t *testing.T) {
	latency := servetest.WithFlags("--latency", serveLatencyFlag.String())

	runServeRows(t, []serveRow{
		{Name: "serve/latency", Leg: servetest.LegOther, Opts: []servetest.Option{latency}, Run: serveLatency},
		{
			Name: "serve/latency-on-rejected", Leg: servetest.LegOther,
			Opts: []servetest.Option{latency, servetest.WithEnforceAuth("")}, Run: serveLatencyOnRejected,
		},
	})
}

// timedCall is one call a latency row times.
type timedCall struct {
	name string
	call func(ctx context.Context) error
}

// atLeastLatency runs each call and fails unless it succeeds (or answers as
// the call expects) and takes at least serveLatencyFlag.
func atLeastLatency(ctx context.Context, calls []timedCall) error {
	for _, c := range calls {
		start := time.Now()

		if err := c.call(ctx); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}

		if d := time.Since(start); d < serveLatencyFlag {
			return fmt.Errorf("%w: %s took %v, want at least %v", errUnexpected, c.name, d, serveLatencyFlag)
		}
	}

	return nil
}

// serveLatency is C03: with --latency 50ms, SDK calls to AWS, Azure and GCP
// each take at least 50 ms.
func serveLatency(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	s3c := awsS3(inst)
	ddb := dynamodb.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))

	ps, err := pubsub.NewService(ctx, gcpOpts(inst, "")...)
	if err != nil {
		return err
	}

	return atLeastLatency(ctx, []timedCall{
		{"s3 CreateBucket", func(ctx context.Context) error {
			_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("c03-bucket")})
			return err
		}},
		{"s3 ListBuckets", func(ctx context.Context) error {
			_, err := s3c.ListBuckets(ctx, &s3.ListBucketsInput{})
			return err
		}},
		{"dynamodb ListTables", func(ctx context.Context) error {
			_, err := ddb.ListTables(ctx, &dynamodb.ListTablesInput{})
			return err
		}},
		{"azure resource group PUT", func(ctx context.Context) error {
			resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups/rg-c03", "2021-04-01"),
				`{"location":"eastus"}`, armHeaders())
			if err != nil {
				return err
			}

			return resp.want("resource group PUT", http.StatusOK, http.StatusCreated)
		}},
		{"pubsub topics create", func(ctx context.Context) error {
			_, err := ps.Projects.Topics.Create("projects/"+defaultProject+"/topics/c03", &pubsub.Topic{}).Context(ctx).Do()
			return err
		}},
	})
}

// serveLatencyOnRejected is C03c: under --enforce-auth the refusals of an
// unsigned AWS call and an Azure call without a token, and the answer to a
// route serve does not implement, each take at least 50 ms.
func serveLatencyOnRejected(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	raw := func(op, method, url, body string, header map[string]string, status ...int) func(context.Context) error {
		return func(ctx context.Context) error {
			resp, err := rawCall(ctx, inst, method, url, body, header)
			if err != nil {
				return err
			}

			return resp.want(op, status...)
		}
	}

	rg := "/subscriptions/" + azureSub + "/resourcegroups/rg-c03c"

	return atLeastLatency(ctx, []timedCall{
		{"unsigned s3 PUT", raw("unsigned s3 PUT", http.MethodPut, inst.URL[servetest.AWS]+"/c03c-bucket", "", nil,
			http.StatusForbidden)},
		{"azure PUT without a token", raw("azure PUT without a token", http.MethodPut, armURL(inst, rg, "2021-04-01"),
			`{"location":"eastus"}`, map[string]string{"Content-Type": "application/json"}, http.StatusUnauthorized)},
		{"azure resource group PUT", raw("azure resource group PUT", http.MethodPut, armURL(inst, rg, "2021-04-01"),
			`{"location":"eastus"}`, armHeaders(), http.StatusOK, http.StatusCreated)},
		{"unknown azure provider", raw("unknown azure provider", http.MethodPut,
			armURL(inst, rg+"/providers/Microsoft.Frob/things/x", "2023-01-01"), `{"location":"eastus"}`, armHeaders(),
			http.StatusNotImplemented)},
	})
}
