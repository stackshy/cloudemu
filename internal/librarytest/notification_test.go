package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Integration Tests: Notification (AWS SNS, Azure Notification Hubs, GCP FCM)
func TestAWSSNSOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testNotificationWithDriver(t, ctx, p.SNS)
}

func TestAzureNotificationHubsOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testNotificationWithDriver(t, ctx, p.NotificationHubs)
}

func TestGCPFCMOperations(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testNotificationWithDriver(t, ctx, p.FCM)
}

func testNotificationWithDriver(t *testing.T, ctx context.Context, d notifdriver.Notification) {
	t.Helper()

	// Create topic
	topic, err := d.CreateTopic(ctx, notifdriver.TopicConfig{
		Name:        "order-events",
		DisplayName: "Order Events",
		Tags:        map[string]string{"team": "commerce"},
	})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	if topic.Name != "order-events" {
		t.Errorf("expected 'order-events', got %q", topic.Name)
	}
	if topic.ResourceID == "" {
		t.Error("expected non-empty ResourceID")
	}

	// Get topic
	got, err := d.GetTopic(ctx, "order-events")
	if err != nil {
		t.Fatalf("GetTopic: %v", err)
	}
	if got.Name != "order-events" {
		t.Errorf("expected 'order-events', got %q", got.Name)
	}

	// Subscribe. SMS auto-confirms across all three providers (AWS SNS email/
	// http/https start pending), so the confirmed assertion holds portably.
	sub, err := d.Subscribe(ctx, notifdriver.SubscriptionConfig{
		TopicID:  "order-events",
		Protocol: "sms",
		Endpoint: "+15551234567",
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if sub.ID == "" {
		t.Error("expected non-empty subscription ID")
	}
	if sub.Status != "confirmed" {
		t.Errorf("expected 'confirmed', got %q", sub.Status)
	}

	// Subscribe another
	sub2, err := d.Subscribe(ctx, notifdriver.SubscriptionConfig{
		TopicID:  "order-events",
		Protocol: "https",
		Endpoint: "https://webhook.example.com/orders",
	})
	if err != nil {
		t.Fatalf("Subscribe (2): %v", err)
	}

	// List subscriptions
	subs, err := d.ListSubscriptions(ctx, "order-events")
	if err != nil {
		t.Fatalf("ListSubscriptions: %v", err)
	}
	if len(subs) != 2 {
		t.Errorf("expected 2 subscriptions, got %d", len(subs))
	}

	// Verify topic subscription count
	topicInfo, _ := d.GetTopic(ctx, "order-events")
	if topicInfo.SubscriptionCount != 2 {
		t.Errorf("expected subscription count 2, got %d", topicInfo.SubscriptionCount)
	}

	// Publish message
	pubOut, err := d.Publish(ctx, notifdriver.PublishInput{
		TopicID: "order-events",
		Subject: "New Order",
		Message: `{"orderId": "12345", "total": 99.99}`,
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if pubOut.MessageID == "" {
		t.Error("expected non-empty message ID")
	}

	// Unsubscribe
	if err := d.Unsubscribe(ctx, sub2.ID); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	subs, _ = d.ListSubscriptions(ctx, "order-events")
	if len(subs) != 1 {
		t.Errorf("expected 1 subscription after unsubscribe, got %d", len(subs))
	}

	// List topics
	topics, err := d.ListTopics(ctx, scope.Scope{})
	if err != nil {
		t.Fatalf("ListTopics: %v", err)
	}
	if len(topics) != 1 {
		t.Errorf("expected 1 topic, got %d", len(topics))
	}

	// Delete topic
	if err := d.DeleteTopic(ctx, "order-events"); err != nil {
		t.Fatalf("DeleteTopic: %v", err)
	}
	_, err = d.GetTopic(ctx, "order-events")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound, got %v", err)
	}
}
