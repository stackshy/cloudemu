package servicebus

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func TestAtomEntitiesCRUDAndConflicts(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	ref := driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "nsatomtest"}

	if _, _, err := m.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatalf("PutNamespace: %v", err)
	}

	gotRef, err := m.ResolveNamespace("NSATOMTEST")
	if err != nil || gotRef != ref {
		t.Fatalf("ResolveNamespace = (%+v, %v), want (%+v, nil)", gotRef, err, ref)
	}

	if _, err := m.ResolveNamespace("missing"); !cerrors.IsNotFound(err) {
		t.Fatalf("ResolveNamespace(missing) err = %v, want NotFound", err)
	}

	q, err := m.CreateNamespaceQueue(ctx, ref, "q1", &driver.AzureQueueSettings{MaxDeliveryCount: 5})
	if err != nil || q.Settings.MaxDeliveryCount != 5 {
		t.Fatalf("CreateNamespaceQueue = (%+v, %v)", q, err)
	}

	if _, err := m.CreateNamespaceQueue(ctx, ref, "q1", &driver.AzureQueueSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate CreateNamespaceQueue err = %v, want AlreadyExists", err)
	}

	if _, err := m.CreateTopic(ctx, ref, "q1", &driver.AzureTopicSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("topic colliding with queue err = %v, want AlreadyExists", err)
	}

	if _, err := m.PutTopic(ctx, ref, "q1", &driver.AzureTopicSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("PutTopic colliding with queue err = %v, want AlreadyExists", err)
	}

	if _, err := m.UpdateNamespaceQueue(ctx, ref, "missing", &driver.AzureQueueSettings{}); !cerrors.IsNotFound(err) {
		t.Fatalf("UpdateNamespaceQueue(missing) err = %v, want NotFound", err)
	}

	q, err = m.UpdateNamespaceQueue(ctx, ref, "q1", &driver.AzureQueueSettings{MaxDeliveryCount: 7})
	if err != nil || q.Settings.MaxDeliveryCount != 7 {
		t.Fatalf("UpdateNamespaceQueue = (%+v, %v)", q, err)
	}

	ent, err := m.GetNamespaceEntity(ctx, ref, "q1")
	if err != nil || ent.Queue == nil || ent.Topic != nil {
		t.Fatalf("GetNamespaceEntity(q1) = (%+v, %v)", ent, err)
	}

	if _, err := m.CreateTopic(ctx, ref, "t1", &driver.AzureTopicSettings{}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err := m.CreateNamespaceQueue(ctx, ref, "t1", &driver.AzureQueueSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("queue colliding with topic err = %v, want AlreadyExists", err)
	}

	if _, err := m.PutNamespaceQueue(ctx, ref, "t1", &driver.AzureQueueSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("PutNamespaceQueue colliding with topic err = %v, want AlreadyExists", err)
	}

	if _, err := m.CreateNamespaceQueue(ctx, ref, "orders/incoming", &driver.AzureQueueSettings{}); err != nil {
		t.Fatalf("CreateNamespaceQueue(orders/incoming): %v", err)
	}

	if _, err := m.CreateNamespaceQueue(ctx, ref, "orders/a/b", &driver.AzureQueueSettings{}); err != nil {
		t.Fatalf("CreateNamespaceQueue(orders/a/b): %v", err)
	}

	root, err := m.GetNamespaceEntity(ctx, ref, "")
	if err != nil || len(root.ChildQueues) != 1 || root.ChildQueues[0].Name != "q1" ||
		len(root.ChildTopics) != 1 || root.ChildTopics[0].Name != "t1" {
		t.Fatalf("root discovery = %+v, %v", root, err)
	}

	prefixEnt, err := m.GetNamespaceEntity(ctx, ref, "orders")
	if err != nil || len(prefixEnt.ChildQueues) != 1 || prefixEnt.ChildQueues[0].Name != "orders/incoming" {
		t.Fatalf("prefix discovery = %+v, %v", prefixEnt, err)
	}

	if _, err := m.GetNamespaceEntity(ctx, ref, "missingprefix"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing prefix err = %v, want NotFound", err)
	}

	if _, err := m.CreateSubscription(ctx, ref, "t1", "s1", &driver.AzureSubscriptionSettings{}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	if _, err := m.CreateSubscription(ctx, ref, "t1", "s1", &driver.AzureSubscriptionSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate CreateSubscription err = %v, want AlreadyExists", err)
	}

	if _, err := m.UpdateSubscription(ctx, ref, "t1", "missing", &driver.AzureSubscriptionSettings{}); !cerrors.IsNotFound(err) {
		t.Fatalf("UpdateSubscription(missing) err = %v, want NotFound", err)
	}

	subRef := &driver.AzureSubscriptionRef{Namespace: ref, Topic: "t1", Name: "s1"}

	if _, err := m.CreateRule(ctx, subRef, "r1", &driver.AzureRuleSettings{
		FilterType: filterTypeSQL,
		SQLFilter:  &driver.AzureSQLExpression{Expression: "env = 'prod'"},
	}); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	if _, err := m.CreateRule(ctx, subRef, "r1", &driver.AzureRuleSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate CreateRule err = %v, want AlreadyExists", err)
	}

	if _, err := m.UpdateRule(ctx, subRef, "missing", &driver.AzureRuleSettings{}); !cerrors.IsNotFound(err) {
		t.Fatalf("UpdateRule(missing) err = %v, want NotFound", err)
	}

	if err := m.DeleteNamespaceRule(ctx, subRef, "r1"); err != nil {
		t.Fatalf("DeleteNamespaceRule(r1): %v", err)
	}

	if err := m.DeleteNamespaceRule(ctx, subRef, "r1"); !cerrors.IsNotFound(err) {
		t.Fatalf("DeleteNamespaceRule(r1 again) err = %v, want NotFound", err)
	}

	if err := m.DeleteNamespaceSubscription(ctx, ref, "t1", "s1"); err != nil {
		t.Fatalf("DeleteNamespaceSubscription(s1): %v", err)
	}

	if err := m.DeleteNamespaceSubscription(ctx, ref, "t1", "s1"); !cerrors.IsNotFound(err) {
		t.Fatalf("DeleteNamespaceSubscription(s1 again) err = %v, want NotFound", err)
	}

	if err := m.DeleteNamespaceEntity(ctx, ref, "q1"); err != nil {
		t.Fatalf("DeleteNamespaceEntity(q1): %v", err)
	}

	if err := m.DeleteNamespaceEntity(ctx, ref, "q1"); !cerrors.IsNotFound(err) {
		t.Fatalf("DeleteNamespaceEntity(q1 again) err = %v, want NotFound", err)
	}
}
