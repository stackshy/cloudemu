package sns_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sns/types"
)

type hit struct {
	header http.Header
	body   string
}

func startEndpoint(t *testing.T) (*httptest.Server, <-chan hit) {
	t.Helper()

	ch := make(chan hit, 8)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- hit{header: r.Header.Clone(), body: string(b)}
	}))
	t.Cleanup(ts.Close)

	return ts, ch
}

func waitHit(t *testing.T, ch <-chan hit) hit {
	t.Helper()

	select {
	case h := <-ch:
		return h
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for delivery")
	}

	return hit{}
}

// TestSDKHTTPSubscriptionConfirmFlow drives the real SNS flow: Subscribe POSTs a
// SubscriptionConfirmation to the endpoint, which confirms through the
// SubscribeURL it was handed; a Publish is then POSTed as a Notification.
func TestSDKHTTPSubscriptionConfirmFlow(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	ep, ch := startEndpoint(t)

	topic, err := client.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("http-flow")})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	sub, err := client.Subscribe(ctx, &awssns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("http"), Endpoint: aws.String(ep.URL),
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if aws.ToString(sub.SubscriptionArn) != "pending confirmation" {
		t.Fatalf("SubscriptionArn = %q", aws.ToString(sub.SubscriptionArn))
	}

	conf := waitHit(t, ch)

	var msg map[string]string
	if err := json.Unmarshal([]byte(conf.body), &msg); err != nil {
		t.Fatalf("confirmation body: %v", err)
	}

	if msg["Type"] != "SubscriptionConfirmation" || conf.header.Get("x-amz-sns-message-type") != "SubscriptionConfirmation" {
		t.Fatalf("not a confirmation: %v %v", msg, conf.header)
	}

	// The cert named by SigningCertURL is served by the emulator.
	cert, err := http.Get(msg["SigningCertURL"]) //nolint:noctx,gosec // test against the in-process emulator
	if err != nil {
		t.Fatalf("fetch SigningCertURL: %v", err)
	}

	pem, _ := io.ReadAll(cert.Body)
	_ = cert.Body.Close()

	if cert.StatusCode != http.StatusOK || !strings.Contains(string(pem), "BEGIN CERTIFICATE") {
		t.Fatalf("SigningCertURL did not serve a certificate: %d", cert.StatusCode)
	}

	subs, err := client.ListSubscriptionsByTopic(ctx, &awssns.ListSubscriptionsByTopicInput{TopicArn: topic.TopicArn})
	if err != nil || len(subs.Subscriptions) != 1 || aws.ToString(subs.Subscriptions[0].SubscriptionArn) != "PendingConfirmation" {
		t.Fatalf("pending subscription listing wrong: %v %+v", err, subs)
	}

	resp, err := http.Get(msg["SubscribeURL"]) //nolint:noctx,gosec // SubscribeURL points at the in-process emulator
	if err != nil {
		t.Fatalf("GET SubscribeURL: %v", err)
	}

	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<SubscriptionArn>arn:aws:sns:") {
		t.Fatalf("SubscribeURL confirm failed: %d %s", resp.StatusCode, body)
	}

	if _, err := client.Publish(ctx, &awssns.PublishInput{
		TopicArn: topic.TopicArn, Message: aws.String("hello"), Subject: aws.String("s"),
		MessageAttributes: map[string]types.MessageAttributeValue{
			"k": {DataType: aws.String("String"), StringValue: aws.String("v")},
		},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	n := waitHit(t, ch)

	var env map[string]any
	if err := json.Unmarshal([]byte(n.body), &env); err != nil {
		t.Fatalf("notification body: %v", err)
	}

	attrs, _ := env["MessageAttributes"].(map[string]any)
	if env["Type"] != "Notification" || env["Message"] != "hello" || attrs["k"] == nil ||
		n.header.Get("x-amz-sns-message-type") != "Notification" {
		t.Fatalf("bad notification: %v %v", env, n.header)
	}
}

func TestSDKConfirmSubscriptionWithBadTokenFails(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()
	ep, ch := startEndpoint(t)

	topic, _ := client.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("http-bad-token")})

	if _, err := client.Subscribe(ctx, &awssns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("https"), Endpoint: aws.String(strings.Replace(ep.URL, "http://", "https://", 1)),
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	_ = ch

	if _, err := client.ConfirmSubscription(ctx, &awssns.ConfirmSubscriptionInput{
		TopicArn: topic.TopicArn, Token: aws.String("nope"),
	}); err == nil {
		t.Fatal("expected an error for a wrong token")
	}
}

func TestSDKDataProtectionPolicyRoundTrip(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	topic, _ := client.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("dpp")})

	got, err := client.GetDataProtectionPolicy(ctx, &awssns.GetDataProtectionPolicyInput{ResourceArn: topic.TopicArn})
	if err != nil || aws.ToString(got.DataProtectionPolicy) != "" {
		t.Fatalf("unset policy: %q %v", aws.ToString(got.DataProtectionPolicy), err)
	}

	policy := `{"Name":"p","Description":"d","Version":"2021-06-01","Statement":[{"Sid":"s"}]}`
	if _, err := client.PutDataProtectionPolicy(ctx, &awssns.PutDataProtectionPolicyInput{
		ResourceArn: topic.TopicArn, DataProtectionPolicy: aws.String(policy),
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, _ = client.GetDataProtectionPolicy(ctx, &awssns.GetDataProtectionPolicyInput{ResourceArn: topic.TopicArn})
	if aws.ToString(got.DataProtectionPolicy) != policy {
		t.Fatalf("Get = %q", aws.ToString(got.DataProtectionPolicy))
	}

	if _, err := client.PutDataProtectionPolicy(ctx, &awssns.PutDataProtectionPolicyInput{
		ResourceArn: topic.TopicArn, DataProtectionPolicy: aws.String("{not json"),
	}); err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
}

func TestSDKGetTopicAttributesDisplayNameEmpty(t *testing.T) {
	client := newSDKClient(t)
	ctx := context.Background()

	topic, _ := client.CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("noname")})

	attrs, err := client.GetTopicAttributes(ctx, &awssns.GetTopicAttributesInput{TopicArn: topic.TopicArn})
	if err != nil {
		t.Fatalf("GetTopicAttributes: %v", err)
	}

	for _, k := range []string{"DisplayName", "Policy", "EffectiveDeliveryPolicy", "Owner", "TopicArn",
		"SubscriptionsConfirmed", "SubscriptionsPending", "SubscriptionsDeleted"} {
		if _, ok := attrs.Attributes[k]; !ok {
			t.Errorf("attribute %s missing", k)
		}
	}

	if attrs.Attributes["DisplayName"] != "" {
		t.Fatalf("DisplayName = %q, want empty", attrs.Attributes["DisplayName"])
	}
}
