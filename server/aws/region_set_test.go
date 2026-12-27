package aws_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestInProcessRegionsAreIsolated: a client of another region reaches its own
// state through NewFromProvider, as it does through serve.
func TestInProcessRegionsAreIsolated(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	if err := regionsAreIsolated(t.Context(), t, ts.URL); err != nil {
		t.Fatal(err)
	}
}

// regionsAreIsolated creates a queue and a topic in eu-west-1 and checks that
// us-east-1 lists neither.
func regionsAreIsolated(ctx context.Context, t *testing.T, url string) error {
	t.Helper()

	ireland, virginia := regionCfg(t, url, "eu-west-1"), regionCfg(t, url, "us-east-1")

	if _, err := awssqs.NewFromConfig(ireland).CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("jobs")}); err != nil {
		return fmt.Errorf("CreateQueue in eu-west-1: %w", err)
	}

	if _, err := awssns.NewFromConfig(ireland).CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("jobs")}); err != nil {
		return fmt.Errorf("CreateTopic in eu-west-1: %w", err)
	}

	for want, cfg := range []aws.Config{virginia, ireland} { // none in the first, one in the second
		queues, err := awssqs.NewFromConfig(cfg).ListQueues(ctx, &awssqs.ListQueuesInput{})
		if err != nil {
			return fmt.Errorf("ListQueues in %s: %w", cfg.Region, err)
		}

		if len(queues.QueueUrls) != want {
			return fmt.Errorf("queue listed in %s: %v, want %d queues", cfg.Region, queues.QueueUrls, want)
		}

		topics, err := awssns.NewFromConfig(cfg).ListTopics(ctx, &awssns.ListTopicsInput{})
		if err != nil {
			return fmt.Errorf("ListTopics in %s: %w", cfg.Region, err)
		}

		if len(topics.Topics) != want {
			return fmt.Errorf("topic listed in %s: %d topics, want %d", cfg.Region, len(topics.Topics), want)
		}
	}

	return nil
}

// TestOneRegionResolutionPerRequest: the region a request is signed for is
// resolved once. The provider that keeps the state, the region the handlers put
// in ARNs and the CloudTrail that records the call are all that region's.
func TestOneRegionResolutionPerRequest(t *testing.T) {
	ctx := t.Context()
	base := cloudemu.NewAWS()
	set := awsserver.NewRegionSet(base, awsserver.DriversFrom)

	ts := httptest.NewServer(set.Server())
	t.Cleanup(ts.Close)

	topic, err := awssns.NewFromConfig(regionCfg(t, ts.URL, "eu-west-1")).CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("one")})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if arn := aws.ToString(topic.TopicArn); !strings.Contains(arn, ":sns:eu-west-1:") {
		t.Errorf("TopicArn = %s, want it in eu-west-1", arn)
	}

	live := set.LiveProviders()
	if len(live) != 2 {
		t.Fatalf("live regions = %d, want the default one and eu-west-1", len(live))
	}

	for region, want := range map[string]int{"us-east-1": 0, "eu-west-1": 1} {
		topics, err := live[region].SNS.ListTopics(ctx, scope.Scope{})
		if err != nil {
			t.Fatal(err)
		}

		events, _, err := live[region].CloudTrail.LookupEvents(ctx, ctdriver.LookupInput{})
		if err != nil {
			t.Fatal(err)
		}

		if len(topics) != want || len(events) != want {
			t.Errorf("%s holds %d topics and %d events, want %d of each", region, len(topics), len(events), want)
		}
	}
}

// TestUnknownRegionAnswers pins the refusal of a region AWS does not have in
// each protocol.
// https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv-troubleshooting.html
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html
func TestUnknownRegionAnswers(t *testing.T) {
	set := awsserver.NewRegionSet(cloudemu.NewAWS(), awsserver.DriversFrom)

	for _, tc := range []struct {
		name, service, method, path, target, form string
		status                                    int
		code                                      string
	}{
		{"json", "dynamodb", http.MethodPost, "/", "DynamoDB_20120810.ListTables", "", http.StatusBadRequest, "InvalidSignatureException"},
		{"query", "sns", http.MethodPost, "/", "", "Action=ListTopics&Version=2010-03-31", http.StatusForbidden, "SignatureDoesNotMatch"},
		{"ec2 query", "ec2", http.MethodPost, "/", "", "Action=DescribeVpcs&Version=2016-11-15", http.StatusForbidden, "SignatureDoesNotMatch"},
		{"rest json", "lambda", http.MethodGet, "/2015-03-31/functions", "", "", http.StatusForbidden, "InvalidSignatureException"},
		{"s3", "s3", http.MethodGet, "/bucket/key", "", "", http.StatusBadRequest, "AuthorizationHeaderMalformed"},
		{"rest xml", "route53", http.MethodGet, "/2013-04-01/hostedzone", "", "", http.StatusForbidden, "SignatureDoesNotMatch"},
	} {
		body := tc.form
		if tc.target != "" {
			body = "{}"
		}

		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
		req.Header.Set("Authorization",
			"AWS4-HMAC-SHA256 Credential=AKID/20260101/zz-fake-1/"+tc.service+"/aws4_request, SignedHeaders=host, Signature=deadbeef")

		if tc.target != "" {
			req.Header.Set("X-Amz-Target", tc.target)
			req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		} else if tc.form != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}

		rec := httptest.NewRecorder()
		set.Server().ServeHTTP(rec, req)

		got := rec.Header().Get("X-Amzn-Errortype") + rec.Body.String()
		if rec.Code != tc.status || !strings.Contains(got, tc.code) || !strings.Contains(got, "Credential should be scoped to a valid region.") {
			t.Errorf("%s: %d %s, want %d %s", tc.name, rec.Code, got, tc.status, tc.code)
		}
	}

	if live := set.LiveProviders(); len(live) != 1 {
		t.Errorf("live regions = %d, want only the default one", len(live))
	}
}

// TestConfiguredRegionIsServed: the default region of a provider is served even
// when AWS does not have it, since the provider was asked for it.
func TestConfiguredRegionIsServed(t *testing.T) {
	set := awsserver.NewRegionSet(cloudemu.NewAWS(config.WithRegion("local")), awsserver.DriversFrom)

	if got := servedRegion(t, set, signedFor("local")); got != "local" {
		t.Errorf("served by %q, want local", got)
	}
}

// TestCloseEndsAddedRegions: closing the provider a server was built from ends
// the Live Tail sessions of a region a request added to it.
func TestCloseEndsAddedRegions(t *testing.T) {
	base := cloudemu.NewAWS()

	ts := httptest.NewServer(awsserver.NewFromProvider(base))
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	call := func(operation, body string) *http.Response {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		req.Header.Set("X-Amz-Target", "Logs_20140328."+operation)
		req.Header.Set("Authorization",
			"AWS4-HMAC-SHA256 Credential=AKID/20260101/eu-west-1/logs/aws4_request, SignedHeaders=host, Signature=deadbeef")

		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}

		t.Cleanup(func() { _ = res.Body.Close() })

		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", operation, res.StatusCode)
		}

		return res
	}

	call("CreateLogGroup", `{"logGroupName":"g"}`)
	tail := call("StartLiveTail", `{"logGroupIdentifiers":["arn:aws:logs:eu-west-1:`+base.AccountID+`:log-group:g"]}`)

	if err := base.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := io.Copy(io.Discard, tail.Body); err != nil {
		t.Errorf("Live Tail session in eu-west-1 is still open after Close: %v", err)
	}
}
