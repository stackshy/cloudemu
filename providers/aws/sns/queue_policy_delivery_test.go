package sns_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	iamprovider "github.com/stackshy/cloudemu/v2/providers/aws/iam"
	snsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sns"
	sqsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	sndriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const policyAccount = "123456789012"

type policyEnv struct {
	sqs       *sqsprovider.Mock
	sns       *snsprovider.Mock
	queueURL  string
	queueARN  string
	topicARN  string
	topicName string
}

func newPolicyEnv(t *testing.T, enforce, withEvaluator bool, fifo bool) *policyEnv {
	t.Helper()

	ctx := context.Background()
	oo := []config.Option{config.WithAccountID(policyAccount), config.WithRegion("us-east-1")}
	if enforce {
		oo = append(oo, config.WithEnforceAuth())
	}

	opts := config.NewOptions(oo...)
	sqs, sns := sqsprovider.New(opts), snsprovider.New(opts)
	sns.SetSQSDeliverer(sqs)

	if withEvaluator {
		sqs.SetPolicyEvaluator(iamprovider.New(opts))
	}

	qname, tname := "inbox", "feed"
	if fifo {
		qname, tname = "inbox.fifo", "feed.fifo"
	}

	q, err := sqs.CreateQueue(ctx, mqdriver.QueueConfig{Name: qname, FIFO: fifo})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: tname, FifoTopic: fifo, ContentBasedDeduplication: fifo})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	return &policyEnv{sqs: sqs, sns: sns, queueURL: q.URL, queueARN: q.ARN, topicARN: topic.ResourceID, topicName: topic.Name}
}

func (e *policyEnv) setPolicy(t *testing.T, doc string) {
	t.Helper()

	if err := e.sqs.SetQueueAttributesRaw(context.Background(), e.queueURL, map[string]string{"Policy": doc}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
}

// delivered publishes once and reports how many messages reached the queue. The
// publish itself must always succeed, as in real SNS.
func (e *policyEnv) delivered(t *testing.T, fifo bool) int {
	t.Helper()

	ctx := context.Background()
	in := sndriver.PublishInput{TopicID: e.topicName, Message: "hello"}

	if fifo {
		in.MessageGroupID = "g1"
	}

	if _, err := e.sns.Publish(ctx, in); err != nil {
		t.Fatalf("Publish must succeed regardless of queue policy: %v", err)
	}

	msgs, err := e.sqs.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: e.queueURL, MaxMessages: 10})
	if err != nil {
		t.Fatalf("ReceiveMessages: %v", err)
	}

	return len(msgs)
}

func snsAllow(queueARN, topicARN string) string {
	return fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"sns.amazonaws.com"},`+
		`"Action":"sqs:SendMessage","Resource":%q,"Condition":{"ArnEquals":{"aws:SourceArn":%q}}}]}`, queueARN, topicARN)
}

func TestSNSToSQSQueuePolicy(t *testing.T) {
	tests := []struct {
		name   string
		policy func(e *policyEnv) string
		want   int
	}{
		{"no policy denied", func(*policyEnv) string { return "" }, 0},
		{"service allow with matching SourceArn", func(e *policyEnv) string { return snsAllow(e.queueARN, e.topicARN) }, 1},
		{"service allow with other topic SourceArn", func(e *policyEnv) string {
			return snsAllow(e.queueARN, "arn:aws:sns:us-east-1:"+policyAccount+":other")
		}, 0},
		{"account root principal does not cover the service", func(e *policyEnv) string {
			return fmt.Sprintf(`{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::%s:root"},`+
				`"Action":"sqs:*","Resource":%q}]}`, policyAccount, e.queueARN)
		}, 0},
		{"wildcard principal with SourceAccount", func(e *policyEnv) string {
			return fmt.Sprintf(`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"sqs:SendMessage","Resource":%q,`+
				`"Condition":{"StringEquals":{"aws:SourceAccount":%q}}}]}`, e.queueARN, policyAccount)
		}, 1},
		{"explicit deny wins", func(e *policyEnv) string {
			return fmt.Sprintf(`{"Statement":[{"Effect":"Allow","Principal":{"Service":"sns.amazonaws.com"},"Action":"sqs:SendMessage","Resource":%q},`+
				`{"Effect":"Deny","Principal":"*","Action":"sqs:SendMessage","Resource":%q}]}`, e.queueARN, e.queueARN)
		}, 0},
		{"malformed policy denies", func(*policyEnv) string { return "{not json" }, 0},
	}

	for _, fifo := range []bool{false, true} {
		for _, tc := range tests {
			t.Run(fmt.Sprintf("fifo=%v/%s", fifo, tc.name), func(t *testing.T) {
				e := newPolicyEnv(t, true, true, fifo)
				if p := tc.policy(e); p != "" {
					e.setPolicy(t, p)
				}

				if got := e.delivered(t, fifo); got != tc.want {
					t.Fatalf("delivered %d messages, want %d", got, tc.want)
				}
			})
		}
	}
}

func TestSNSToSQSPolicyChangeTakesEffect(t *testing.T) {
	e := newPolicyEnv(t, true, true, false)

	if got := e.delivered(t, false); got != 0 {
		t.Fatalf("before policy: %d", got)
	}

	e.setPolicy(t, snsAllow(e.queueARN, e.topicARN))

	if got := e.delivered(t, false); got != 1 {
		t.Fatalf("after allow policy: %d", got)
	}
}

func TestSNSToSQSPolicyAtCreateQueue(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions(config.WithAccountID(policyAccount), config.WithRegion("us-east-1"), config.WithEnforceAuth())
	sqs, sns := sqsprovider.New(opts), snsprovider.New(opts)
	sns.SetSQSDeliverer(sqs)
	sqs.SetPolicyEvaluator(iamprovider.New(opts))

	qARN := "arn:aws:sqs:us-east-1:" + policyAccount + ":inbox"
	tARN := "arn:aws:sns:us-east-1:" + policyAccount + ":feed"

	q, err := sqs.CreateQueue(ctx, mqdriver.QueueConfig{Name: "inbox", Policy: snsAllow(qARN, tARN)})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	topic, err := sns.CreateTopic(ctx, sndriver.TopicConfig{Name: "feed"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err := sns.Subscribe(ctx, sndriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	if _, err := sns.Publish(ctx, sndriver.PublishInput{TopicID: topic.Name, Message: "m"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msgs, _ := sqs.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
	if len(msgs) != 1 {
		t.Fatalf("create-time policy: delivered %d, want 1", len(msgs))
	}
}

func TestSNSToSQSPolicySurvivesSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	e := newPolicyEnv(t, true, true, false)
	e.setPolicy(t, snsAllow(e.queueARN, e.topicARN))

	qs, err := snapshottest.Take(ctx, e.sqs, snapshot.Options{})
	if err != nil {
		t.Fatalf("sqs snapshot: %v", err)
	}

	ns, err := snapshottest.Take(ctx, e.sns, snapshot.Options{})
	if err != nil {
		t.Fatalf("sns snapshot: %v", err)
	}

	opts := config.NewOptions(config.WithAccountID(policyAccount), config.WithRegion("us-east-1"), config.WithEnforceAuth())
	sqs2, sns2 := sqsprovider.New(opts), snsprovider.New(opts)
	sns2.SetSQSDeliverer(sqs2)
	sqs2.SetPolicyEvaluator(iamprovider.New(opts))

	if err := sqs2.Restore(ctx, qs); err != nil {
		t.Fatalf("sqs restore: %v", err)
	}

	if err := sns2.Restore(ctx, ns); err != nil {
		t.Fatalf("sns restore: %v", err)
	}

	if _, err := sns2.Publish(ctx, sndriver.PublishInput{TopicID: e.topicName, Message: "m"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	msgs, _ := sqs2.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: e.queueURL, MaxMessages: 10})
	if len(msgs) != 1 {
		t.Fatalf("restored policy: delivered %d, want 1", len(msgs))
	}
}

func TestSNSToSQSWithoutEnforceAuthIgnoresPolicy(t *testing.T) {
	e := newPolicyEnv(t, false, true, false)

	if got := e.delivered(t, false); got != 1 {
		t.Fatalf("auth off, no policy: delivered %d, want 1", got)
	}
}

func TestSNSToSQSNilEvaluatorFailsClosed(t *testing.T) {
	e := newPolicyEnv(t, true, false, false)
	e.setPolicy(t, snsAllow(e.queueARN, e.topicARN))

	if got := e.delivered(t, false); got != 0 {
		t.Fatalf("enforce on, no evaluator: delivered %d, want 0 (fail closed)", got)
	}
}

func TestSNSConfirmationTokenUnguessable(t *testing.T) {
	ctx := context.Background()
	m := snsprovider.New(config.NewOptions())

	topic, err := m.CreateTopic(ctx, sndriver.TopicConfig{Name: "t"})
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{}

	for i := 0; i < 20; i++ {
		sub, err := m.Subscribe(ctx, sndriver.SubscriptionConfig{
			TopicID: topic.Name, Protocol: "email", Endpoint: fmt.Sprintf("a%d@example.com", i),
		})
		if err != nil {
			t.Fatal(err)
		}

		tok := sub.ConfirmationToken
		if len(tok) != 256 || seen[tok] {
			t.Fatalf("token len=%d dup=%v", len(tok), seen[tok])
		}

		for _, c := range tok {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				t.Fatalf("non-hex char %q in token", c)
			}
		}

		seen[tok] = true

		if _, err := m.ConfirmSubscription(ctx, topic.Name, tok); err != nil {
			t.Fatalf("confirm by token: %v", err)
		}
	}
}
