package sns_test

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SignatureVersion 1 is SHA1withRSA
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	snsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sns"
	sqsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const receiveWait = 5 * time.Second

type received struct {
	header http.Header
	body   string
}

// newReceiver starts an http endpoint that records every POST on a channel.
// statuses, when given, are returned in order before falling back to 200.
func newReceiver(t *testing.T, statuses ...int) (*httptest.Server, <-chan received) {
	t.Helper()

	ch := make(chan received, 16)

	var calls atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- received{header: r.Header.Clone(), body: string(b)}

		if n := int(calls.Add(1)) - 1; n < len(statuses) {
			w.WriteHeader(statuses[n])
		}
	}))
	t.Cleanup(ts.Close)

	return ts, ch
}

func next(t *testing.T, ch <-chan received) received {
	t.Helper()

	select {
	case r := <-ch:
		return r
	case <-time.After(receiveWait):
		t.Fatal("timed out waiting for an http delivery")
	}

	return received{}
}

func expectNone(t *testing.T, ch <-chan received) {
	t.Helper()

	select {
	case r := <-ch:
		t.Fatalf("unexpected delivery: %s", r.body)
	case <-time.After(300 * time.Millisecond):
	}
}

func decode(t *testing.T, r received) map[string]string {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal([]byte(r.body), &m); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, r.body)
	}

	out := map[string]string{}

	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}

	return out
}

func newHTTPEnv(t *testing.T) (*snsprovider.Mock, *sndriver.TopicInfo) {
	t.Helper()

	m := snsprovider.New(config.NewOptions())

	topic, err := m.CreateTopic(context.Background(), sndriver.TopicConfig{Name: "web"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	return m, topic
}

func verifySignature(t *testing.T, m *snsprovider.Mock, msg map[string]string, fields []string) {
	t.Helper()

	certPEM, err := m.SigningCertificatePEM()
	if err != nil {
		t.Fatalf("SigningCertificatePEM: %v", err)
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("signing certificate is not PEM")
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}

	var sb strings.Builder
	for _, f := range fields {
		sb.WriteString(f + "\n" + msg[f] + "\n")
	}

	sig, err := base64.StdEncoding.DecodeString(msg["Signature"])
	if err != nil {
		t.Fatalf("signature not base64: %v", err)
	}

	pub, _ := cert.PublicKey.(*rsa.PublicKey)

	if msg["SignatureVersion"] == "2" {
		sum := sha256.Sum256([]byte(sb.String()))
		err = rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig)
	} else {
		sum := sha1.Sum([]byte(sb.String())) //nolint:gosec // see import
		err = rsa.VerifyPKCS1v15(pub, crypto.SHA1, sum[:], sig)
	}

	if err != nil {
		t.Fatalf("signature does not verify against the served certificate: %v", err)
	}
}

var (
	confirmationFields = []string{"Message", "MessageId", "SubscribeURL", "Timestamp", "Token", "TopicArn", "Type"}
	notificationFields = []string{"Message", "MessageId", "Subject", "Timestamp", "TopicArn", "Type"}
)

func TestHTTPSubscriptionConfirmationAndNotification(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t)

	sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if sub.Status != "pending" {
		t.Fatalf("status = %q, want pending", sub.Status)
	}

	conf := next(t, ch)
	if got := conf.header.Get("x-amz-sns-message-type"); got != "SubscriptionConfirmation" {
		t.Fatalf("message-type header = %q", got)
	}

	if conf.header.Get("x-amz-sns-subscription-arn") != "" {
		t.Fatal("confirmation must not carry x-amz-sns-subscription-arn")
	}

	if conf.header.Get("x-amz-sns-topic-arn") != topic.ResourceID || conf.header.Get("x-amz-sns-message-id") == "" {
		t.Fatalf("bad topic/message-id headers: %v", conf.header)
	}

	if conf.header.Get("Content-Type") != "text/plain; charset=UTF-8" ||
		conf.header.Get("User-Agent") != "Amazon Simple Notification Service Agent" {
		t.Fatalf("bad content-type/user-agent: %v", conf.header)
	}

	body := decode(t, conf)
	if body["Type"] != "SubscriptionConfirmation" || body["Token"] != sub.ConfirmationToken ||
		!strings.Contains(body["SubscribeURL"], "Action=ConfirmSubscription&TopicArn="+topic.ResourceID+"&Token="+body["Token"]) {
		t.Fatalf("bad confirmation body: %v", body)
	}

	verifySignature(t, m, body, confirmationFields)

	// Pending subscriptions receive no notifications.
	if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "early"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	expectNone(t, ch)

	confirmed, err := m.ConfirmSubscription(ctx, topic.Name, body["Token"])
	if err != nil || confirmed.Status != "confirmed" {
		t.Fatalf("ConfirmSubscription: %v %+v", err, confirmed)
	}

	if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "hello", Subject: "subj"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	n := next(t, ch)
	if n.header.Get("x-amz-sns-message-type") != "Notification" || n.header.Get("x-amz-sns-subscription-arn") != sub.ID {
		t.Fatalf("bad notification headers: %v", n.header)
	}

	nb := decode(t, n)
	if nb["Message"] != "hello" || nb["Subject"] != "subj" || nb["TopicArn"] != topic.ResourceID {
		t.Fatalf("bad notification body: %v", nb)
	}

	verifySignature(t, m, nb, notificationFields)
}

func TestHTTPRawMessageDelivery(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t)

	sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL,
		Attributes: map[string]string{"RawMessageDelivery": "true"},
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if _, err := m.ConfirmSubscription(ctx, topic.Name, decode(t, next(t, ch))["Token"]); err != nil {
		t.Fatalf("ConfirmSubscription: %v", err)
	}

	if _, err := m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "plain body"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	n := next(t, ch)
	if n.body != "plain body" || n.header.Get("x-amz-sns-rawdelivery") != "true" ||
		n.header.Get("x-amz-sns-subscription-arn") != sub.ID {
		t.Fatalf("raw delivery wrong: body=%q headers=%v", n.body, n.header)
	}
}

func TestHTTPSignatureVersion2(t *testing.T) {
	ctx := context.Background()
	m := snsprovider.New(config.NewOptions())

	topic, err := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "v2", SignatureVersion: "2"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	ts, ch := newReceiver(t)

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	body := decode(t, next(t, ch))
	if body["SignatureVersion"] != "2" {
		t.Fatalf("SignatureVersion = %q", body["SignatureVersion"])
	}

	verifySignature(t, m, body, confirmationFields)
}

func TestHTTPDeliveryRetriesServerErrors(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t, http.StatusServiceUnavailable, http.StatusInternalServerError)

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	for i := 0; i < 3; i++ {
		next(t, ch) // two 5xx then a 200: the same confirmation, three attempts
	}

	expectNone(t, ch)
}

func TestHTTPDeliveryDoesNotRetryClientErrors(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t, http.StatusBadRequest)

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	next(t, ch)
	expectNone(t, ch)
}

func TestHTTPUnsubscribeSendsUnsubscribeConfirmation(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)
	ts, ch := newReceiver(t)

	sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: ts.URL})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if _, err := m.ConfirmSubscription(ctx, topic.Name, decode(t, next(t, ch))["Token"]); err != nil {
		t.Fatalf("ConfirmSubscription: %v", err)
	}

	if err := m.Unsubscribe(ctx, sub.ID); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}

	u := next(t, ch)
	if u.header.Get("x-amz-sns-message-type") != "UnsubscribeConfirmation" ||
		decode(t, u)["Type"] != "UnsubscribeConfirmation" {
		t.Fatalf("bad unsubscribe confirmation: %v %s", u.header, u.body)
	}
}

func TestHTTPSubscribeRejectsMismatchedScheme(t *testing.T) {
	m, topic := newHTTPEnv(t)

	_, err := m.Subscribe(context.Background(),
		sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "https", Endpoint: "http://example.com/x"})
	if err == nil {
		t.Fatal("expected an error for an https subscription with an http endpoint")
	}
}

func TestPublishDoesNotWaitForSlowSubscriber(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))

	t.Cleanup(func() { close(release); slow.Close() })

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "http", Endpoint: slow.URL}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	done := make(chan struct{})

	go func() {
		_, _ = m.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "x"})

		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on a slow http subscriber")
	}
}

func TestSQSRawDeliveryCarriesMessageAttributes(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()
	sqs := sqsprovider.New(opts)
	m := snsprovider.New(opts)
	m.SetSQSDeliverer(sqs)

	q, err := sqs.CreateQueue(ctx, mqdriver.QueueConfig{Name: "raw"})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	topic, _ := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "attrs"})

	if _, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN,
		Attributes: map[string]string{"RawMessageDelivery": "true"},
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	bin := base64.StdEncoding.EncodeToString([]byte{1, 2, 3})

	if _, err := m.Publish(ctx, sndriver.PublishInput{
		TopicID: topic.Name, Message: "raw",
		AttributeEntries: map[string]sndriver.MessageAttribute{
			"s": {DataType: "String", Value: "v"},
			"n": {DataType: "Number", Value: "42"},
			"b": {DataType: "Binary", Value: bin},
		},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msgs, err := sqs.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ReceiveMessages: %v (%d)", err, len(msgs))
	}

	got := msgs[0].MessageAttributes
	if msgs[0].Body != "raw" || got["s"].StringValue != "v" || got["n"].DataType != "Number" ||
		got["n"].StringValue != "42" || got["b"].DataType != "Binary" || string(got["b"].BinaryValue) != "\x01\x02\x03" {
		t.Fatalf("attributes not carried: body=%q %+v", msgs[0].Body, got)
	}
}

func TestDataProtectionPolicy(t *testing.T) {
	ctx := context.Background()
	m, topic := newHTTPEnv(t)

	if p, err := m.GetDataProtectionPolicy(ctx, topic.Name); err != nil || p != "" {
		t.Fatalf("unset policy = %q, %v", p, err)
	}

	policy := `{"Name":"p","Description":"d","Version":"2021-06-01","Statement":[{"Sid":"s"}]}`
	if err := m.PutDataProtectionPolicy(ctx, topic.Name, policy); err != nil {
		t.Fatalf("Put: %v", err)
	}

	if p, _ := m.GetDataProtectionPolicy(ctx, topic.Name); p != policy {
		t.Fatalf("Get = %q", p)
	}

	for _, bad := range []string{"not json", `{}`, `{"Name":"p","Version":"v","Statement":[]}`} {
		if err := m.PutDataProtectionPolicy(ctx, topic.Name, bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	if err := m.PutDataProtectionPolicy(ctx, topic.Name, ""); err != nil {
		t.Fatalf("clear: %v", err)
	}

	if p, _ := m.GetDataProtectionPolicy(ctx, topic.Name); p != "" {
		t.Fatalf("policy not cleared: %q", p)
	}

	if err := m.PutDataProtectionPolicy(ctx, "missing", policy); err == nil {
		t.Fatal("expected NotFound for a missing topic")
	}
}
