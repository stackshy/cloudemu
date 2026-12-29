package aws_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestGenerationChangesOnEveryWrite writes to the state that SQS and SNS nest in
// a queue and a topic. TestGuardVersionedGenerationTracksEveryChange in persist
// calls every method of every such service.
func TestGenerationChangesOnEveryWrite(t *testing.T) {
	p, ctx := aws.New(), t.Context()

	var url, receipt, sub string

	err := snapshottest.MovesOnWrites(p.SQS,
		snapshottest.Call{Name: "CreateQueue", Do: func() error {
			q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "q"})
			if err == nil {
				url = q.URL
			}

			return err
		}},
		snapshottest.Call{Name: "ListQueues", Read: true, Do: func() error {
			_, err := p.SQS.ListQueues(ctx, "")

			return err
		}},
		snapshottest.Call{Name: "SendMessage", Do: func() error {
			_, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: url, Body: "m"})

			return err
		}},
		snapshottest.Call{Name: "ReceiveMessages", Do: func() error {
			msgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 1})
			if err == nil && len(msgs) == 1 {
				receipt = msgs[0].ReceiptHandle
			}

			return err
		}},
		snapshottest.Call{Name: "DeleteMessage", Do: func() error { return p.SQS.DeleteMessage(ctx, url, receipt) }},
		snapshottest.Call{Name: "DeleteQueue", Do: func() error { return p.SQS.DeleteQueue(ctx, url) }},
	)
	if err != nil {
		t.Error(err)
	}

	err = snapshottest.MovesOnWrites(p.SNS,
		snapshottest.Call{Name: "CreateTopic", Do: func() error {
			_, err := p.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "t"})

			return err
		}},
		snapshottest.Call{Name: "Subscribe", Do: func() error {
			info, err := p.SNS.Subscribe(ctx, notifdriver.SubscriptionConfig{TopicID: "t", Protocol: "email", Endpoint: "a@example.com"})
			if err == nil {
				sub = info.ID
			}

			return err
		}},
		snapshottest.Call{Name: "ListTopics", Read: true, Do: func() error {
			_, err := p.SNS.ListTopics(ctx, scope.Scope{})

			return err
		}},
		snapshottest.Call{Name: "Unsubscribe", Do: func() error { return p.SNS.Unsubscribe(ctx, sub) }},
	)
	if err != nil {
		t.Error(err)
	}
}
