package librarytest

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestFIFODeduplication(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// Create FIFO queue
	qInfo, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{
		Name: "test-queue.fifo",
		FIFO: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Send first message
	out1, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
		QueueURL:        qInfo.URL,
		Body:            "hello",
		GroupID:         "group1",
		DeduplicationID: "dedup-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Send duplicate within 5-min window, should return same message ID
	out2, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
		QueueURL:        qInfo.URL,
		Body:            "hello again",
		GroupID:         "group1",
		DeduplicationID: "dedup-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out1.MessageID != out2.MessageID {
		t.Errorf("duplicate within 5 min should return same MessageID: got %s and %s", out1.MessageID, out2.MessageID)
	}

	// Verify only 1 message in queue
	info, _ := p.SQS.GetQueueInfo(ctx, qInfo.URL)
	if info.ApproxMessageCount != 1 {
		t.Errorf("expected 1 message in queue, got %d", info.ApproxMessageCount)
	}

	// Advance clock past 5-minute window
	clock.Advance(6 * time.Minute)

	// Send same dedup ID again, should be accepted as new message
	out3, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
		QueueURL:        qInfo.URL,
		Body:            "hello after window",
		GroupID:         "group1",
		DeduplicationID: "dedup-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out3.MessageID == out1.MessageID {
		t.Error("message after 5 min window should have new MessageID")
	}
}

// Feature: Dead-Letter Queue Tests
func TestDeadLetterQueue(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewAWS(config.WithClock(clock))

	// 1. Create the DLQ first
	dlq, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{
		Name: "my-queue-dlq",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Create main queue with DLQ configured (maxReceiveCount=2)
	mainQ, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{
		Name:              "my-queue",
		VisibilityTimeout: 1,
		DeadLetterQueue: &mqdriver.DeadLetterConfig{
			TargetQueueURL:  dlq.URL,
			MaxReceiveCount: 2,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Send a message
	_, err = p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
		QueueURL: mainQ.URL,
		Body:     "process me",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 4. Receive the message twice (simulating failed processing: not deleting it)
	for i := 0; i < 2; i++ {
		msgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
			QueueURL: mainQ.URL,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 1 {
			t.Fatalf("receive %d: expected 1 message, got %d", i+1, len(msgs))
		}
		// Don't delete, simulating failure. Make it visible again.
		clock.Advance(2 * time.Second)
	}

	// 5. Third receive should trigger DLQ move (receiveCount exceeds maxReceiveCount=2)
	msgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
		QueueURL: mainQ.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Errorf("expected 0 messages in main queue after DLQ move, got %d", len(msgs))
	}

	// 6. Verify message is now in the DLQ
	dlqInfo, err := p.SQS.GetQueueInfo(ctx, dlq.URL)
	if err != nil {
		t.Fatal(err)
	}
	if dlqInfo.ApproxMessageCount != 1 {
		t.Errorf("expected 1 message in DLQ, got %d", dlqInfo.ApproxMessageCount)
	}

	// 7. Receive from DLQ to verify message body
	dlqMsgs, err := p.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
		QueueURL: dlq.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(dlqMsgs) != 1 {
		t.Fatalf("expected 1 DLQ message, got %d", len(dlqMsgs))
	}
	if dlqMsgs[0].Body != "process me" {
		t.Errorf("expected DLQ message body 'process me', got %q", dlqMsgs[0].Body)
	}
}

func TestDeadLetterQueueAzure(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewAzure(config.WithClock(clock))

	dlq, err := p.ServiceBus.CreateQueue(ctx, mqdriver.QueueConfig{Name: "sb-dlq"})
	if err != nil {
		t.Fatal(err)
	}

	mainQ, err := p.ServiceBus.CreateQueue(ctx, mqdriver.QueueConfig{
		Name:              "sb-main",
		VisibilityTimeout: 1,
		DeadLetterQueue:   &mqdriver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	p.ServiceBus.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: mainQ.URL, Body: "hello"})

	// First receive succeeds
	msgs, _ := p.ServiceBus.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: mainQ.URL})
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	clock.Advance(2 * time.Second)

	// Second receive moves to DLQ (receiveCount=2 > maxReceiveCount=1)
	msgs, _ = p.ServiceBus.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: mainQ.URL})
	if len(msgs) != 0 {
		t.Errorf("expected 0 messages after DLQ move, got %d", len(msgs))
	}

	dlqMsgs, _ := p.ServiceBus.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: dlq.URL})
	if len(dlqMsgs) != 1 || dlqMsgs[0].Body != "hello" {
		t.Errorf("expected DLQ message with body 'hello', got %v", dlqMsgs)
	}
}

func TestDeadLetterQueueGCP(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewGCP(config.WithClock(clock))

	dlq, err := p.PubSub.CreateQueue(ctx, mqdriver.QueueConfig{Name: "ps-dlq"})
	if err != nil {
		t.Fatal(err)
	}

	mainQ, err := p.PubSub.CreateQueue(ctx, mqdriver.QueueConfig{
		Name:              "ps-main",
		VisibilityTimeout: 1,
		DeadLetterQueue:   &mqdriver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	p.PubSub.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: mainQ.URL, Body: "gcp-msg"})

	msgs, _ := p.PubSub.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: mainQ.URL})
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	clock.Advance(2 * time.Second)

	msgs, _ = p.PubSub.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: mainQ.URL})
	if len(msgs) != 0 {
		t.Errorf("expected 0 messages after DLQ move, got %d", len(msgs))
	}

	dlqMsgs, _ := p.PubSub.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: dlq.URL})
	if len(dlqMsgs) != 1 || dlqMsgs[0].Body != "gcp-msg" {
		t.Errorf("expected DLQ message with body 'gcp-msg', got %v", dlqMsgs)
	}
}

// Message Queue Enhancement Tests
func TestBatchSendMessages(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    mqdriver.MessageQueue
	}{
		{"AWS", awsP.SQS},
		{"Azure", azureP.ServiceBus},
		{"GCP", gcpP.PubSub},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			q, err := p.d.CreateQueue(ctx, mqdriver.QueueConfig{Name: "batch-send-q"})
			if err != nil {
				t.Fatalf("CreateQueue: %v", err)
			}

			result, err := p.d.SendMessageBatch(ctx, q.URL, []mqdriver.BatchSendEntry{
				{ID: "1", Body: "message one"},
				{ID: "2", Body: "message two"},
				{ID: "3", Body: "message three"},
			})
			if err != nil {
				t.Fatalf("SendMessageBatch: %v", err)
			}
			if len(result.Successful) != 3 {
				t.Errorf("expected 3 successful, got %d", len(result.Successful))
			}

			// Receive all messages
			var received []mqdriver.Message
			msgs, err := p.d.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
				QueueURL:    q.URL,
				MaxMessages: 10,
			})
			if err != nil {
				t.Fatalf("ReceiveMessages: %v", err)
			}
			received = append(received, msgs...)
			if len(received) < 3 {
				t.Errorf("expected at least 3 messages, got %d", len(received))
			}
		})
	}
}

func TestBatchDeleteMessages(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    mqdriver.MessageQueue
	}{
		{"AWS", awsP.SQS},
		{"Azure", azureP.ServiceBus},
		{"GCP", gcpP.PubSub},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			q, err := p.d.CreateQueue(ctx, mqdriver.QueueConfig{Name: "batch-del-q"})
			if err != nil {
				t.Fatalf("CreateQueue: %v", err)
			}

			// Send messages
			for i := 0; i < 3; i++ {
				_, err = p.d.SendMessage(ctx, mqdriver.SendMessageInput{
					QueueURL: q.URL,
					Body:     "msg",
				})
				if err != nil {
					t.Fatalf("SendMessage %d: %v", i, err)
				}
			}

			// Receive
			msgs, err := p.d.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
				QueueURL:    q.URL,
				MaxMessages: 10,
			})
			if err != nil {
				t.Fatalf("ReceiveMessages: %v", err)
			}

			entries := make([]mqdriver.BatchDeleteEntry, len(msgs))
			for i, m := range msgs {
				entries[i] = mqdriver.BatchDeleteEntry{
					ID:            m.MessageID,
					ReceiptHandle: m.ReceiptHandle,
				}
			}

			delResult, err := p.d.DeleteMessageBatch(ctx, q.URL, entries)
			if err != nil {
				t.Fatalf("DeleteMessageBatch: %v", err)
			}
			if len(delResult.Successful) != len(msgs) {
				t.Errorf("expected %d successful deletes, got %d", len(msgs), len(delResult.Successful))
			}

			// Verify empty
			remaining, err := p.d.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
				QueueURL:    q.URL,
				MaxMessages: 10,
			})
			if err != nil {
				t.Fatalf("ReceiveMessages after delete: %v", err)
			}
			if len(remaining) != 0 {
				t.Errorf("expected 0 messages after batch delete, got %d", len(remaining))
			}
		})
	}
}

func TestQueueAttributes(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    mqdriver.MessageQueue
	}{
		{"AWS", awsP.SQS},
		{"Azure", azureP.ServiceBus},
		{"GCP", gcpP.PubSub},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			q, err := p.d.CreateQueue(ctx, mqdriver.QueueConfig{
				Name:              "attr-q",
				VisibilityTimeout: 30,
			})
			if err != nil {
				t.Fatalf("CreateQueue: %v", err)
			}

			attrs, err := p.d.GetQueueAttributes(ctx, q.URL)
			if err != nil {
				t.Fatalf("GetQueueAttributes: %v", err)
			}
			if attrs.VisibilityTimeout != 30 {
				t.Errorf("expected visibility timeout 30, got %d", attrs.VisibilityTimeout)
			}

			// Set attributes
			err = p.d.SetQueueAttributes(ctx, q.URL, map[string]int{
				"VisibilityTimeout": 60,
			})
			if err != nil {
				t.Fatalf("SetQueueAttributes: %v", err)
			}

			attrs, err = p.d.GetQueueAttributes(ctx, q.URL)
			if err != nil {
				t.Fatalf("GetQueueAttributes after set: %v", err)
			}
			if attrs.VisibilityTimeout != 60 {
				t.Errorf("expected visibility timeout 60, got %d", attrs.VisibilityTimeout)
			}
		})
	}
}

func TestPurgeQueue(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    mqdriver.MessageQueue
	}{
		{"AWS", awsP.SQS},
		{"Azure", azureP.ServiceBus},
		{"GCP", gcpP.PubSub},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			q, err := p.d.CreateQueue(ctx, mqdriver.QueueConfig{Name: "purge-q"})
			if err != nil {
				t.Fatalf("CreateQueue: %v", err)
			}

			// Send messages
			for i := 0; i < 5; i++ {
				_, err = p.d.SendMessage(ctx, mqdriver.SendMessageInput{
					QueueURL: q.URL,
					Body:     "to-purge",
				})
				if err != nil {
					t.Fatalf("SendMessage: %v", err)
				}
			}

			// Purge
			err = p.d.PurgeQueue(ctx, q.URL)
			if err != nil {
				t.Fatalf("PurgeQueue: %v", err)
			}

			// Verify empty
			msgs, err := p.d.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{
				QueueURL:    q.URL,
				MaxMessages: 10,
			})
			if err != nil {
				t.Fatalf("ReceiveMessages after purge: %v", err)
			}
			if len(msgs) != 0 {
				t.Errorf("expected 0 messages after purge, got %d", len(msgs))
			}
		})
	}
}
