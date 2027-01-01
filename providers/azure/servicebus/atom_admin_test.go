package servicebus

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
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
		len(root.ChildTopics) != 1 || root.ChildTopics[0].Name != "t1" ||
		len(root.ChildPrefixes) != 1 || root.ChildPrefixes[0] != "orders" {
		t.Fatalf("root discovery = %+v, %v", root, err)
	}

	prefixEnt, err := m.GetNamespaceEntity(ctx, ref, "orders")
	if err != nil || len(prefixEnt.ChildQueues) != 1 || prefixEnt.ChildQueues[0].Name != "orders/incoming" ||
		len(prefixEnt.ChildPrefixes) != 1 || prefixEnt.ChildPrefixes[0] != "orders/a" {
		t.Fatalf("prefix discovery = %+v, %v", prefixEnt, err)
	}

	nestedEnt, err := m.GetNamespaceEntity(ctx, ref, "orders/a")
	if err != nil || len(nestedEnt.ChildQueues) != 1 || nestedEnt.ChildQueues[0].Name != "orders/a/b" {
		t.Fatalf("nested prefix discovery = %+v, %v", nestedEnt, err)
	}

	if _, err := m.GetNamespaceEntity(ctx, ref, "missingprefix"); !cerrors.IsNotFound(err) {
		t.Fatalf("missing prefix err = %v, want NotFound", err)
	}

	// Case-insensitive cross-type collisions across Create* and ARM Put*.
	if _, err := m.CreateTopic(ctx, ref, "Q1", &driver.AzureTopicSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("case-folded CreateTopic colliding with q1 err = %v, want AlreadyExists", err)
	}

	if _, err := m.PutTopic(ctx, ref, "Q1", &driver.AzureTopicSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("case-folded PutTopic colliding with q1 err = %v, want AlreadyExists", err)
	}

	if _, err := m.CreateNamespaceQueue(ctx, ref, "T1", &driver.AzureQueueSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("case-folded CreateNamespaceQueue colliding with t1 err = %v, want AlreadyExists", err)
	}

	if _, err := m.PutNamespaceQueue(ctx, ref, "T1", &driver.AzureQueueSettings{}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("case-folded PutNamespaceQueue colliding with t1 err = %v, want AlreadyExists", err)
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

func TestAtomUpdateAtomicityAndTopicDupWindowPropagation(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	ref := driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "nsatomtx"}

	if _, _, err := m.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatalf("PutNamespace: %v", err)
	}

	// Failed queue update when DLQ is gone must not mutate main queue VisibilityTimeout.
	q, err := m.CreateNamespaceQueue(ctx, ref, "atomicq", &driver.AzureQueueSettings{LockDuration: "PT1M"})
	if err != nil {
		t.Fatalf("CreateNamespaceQueue: %v", err)
	}

	if err := m.DeleteQueue(ctx, q.DeadLetterURL); err != nil {
		t.Fatalf("DeleteQueue(dlq): %v", err)
	}

	if _, err := m.UpdateNamespaceQueue(ctx, ref, "atomicq", &driver.AzureQueueSettings{LockDuration: "PT2M"}); err == nil {
		t.Fatal("UpdateNamespaceQueue with deleted DLQ should fail")
	}

	attrs, err := m.GetQueueAttributes(ctx, q.URL)
	if err != nil || attrs.VisibilityTimeout != 60 {
		t.Fatalf("main queue VisibilityTimeout = (%d, %v), want (60, nil)", attrs.VisibilityTimeout, err)
	}

	// Updating a topic's duplicate-detection window applies to existing subscription stores.
	if _, err := m.CreateTopic(ctx, ref, "deduptopic", &driver.AzureTopicSettings{
		RequiresDuplicateDetection:          true,
		DuplicateDetectionHistoryTimeWindow: "PT10M",
	}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	sub, err := m.CreateSubscription(ctx, ref, "deduptopic", "sub1", &driver.AzureSubscriptionSettings{
		DefaultRule: &driver.AzureRuleSettings{
			FilterType: filterTypeSQL,
			SQLFilter:  &driver.AzureSQLExpression{Expression: "1=1"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	if _, err := m.UpdateTopic(ctx, ref, "deduptopic", &driver.AzureTopicSettings{
		RequiresDuplicateDetection:          true,
		DuplicateDetectionHistoryTimeWindow: "PT20M",
	}); err != nil {
		t.Fatalf("UpdateTopic: %v", err)
	}

	send := &driver.SendMessageInput{Body: "one", SystemProperties: map[string]string{"MessageId": "mid-1"}}
	if err := m.PublishToTopic(ctx, ref.Name, "deduptopic", send); err != nil {
		t.Fatalf("first PublishToTopic: %v", err)
	}

	clk.Advance(15 * time.Minute)

	if err := m.PublishToTopic(ctx, ref.Name, "deduptopic", send); err != nil {
		t.Fatalf("second PublishToTopic: %v", err)
	}

	subAttrs, err := m.GetQueueAttributes(ctx, sub.URL)
	if err != nil || subAttrs.ApproximateMessageCount != 1 {
		t.Fatalf("subscription ApproximateMessageCount = (%d, %v), want (1, nil)", subAttrs.ApproximateMessageCount, err)
	}

	// Unknown rule filter type is rejected as Unimplemented.
	subRef := &driver.AzureSubscriptionRef{Namespace: ref, Topic: "deduptopic", Name: "sub1"}
	if _, err := m.CreateRule(ctx, subRef, "bad", &driver.AzureRuleSettings{FilterType: "UnsupportedFilter"}); cerrors.GetCode(err) != cerrors.Unimplemented {
		t.Fatalf("CreateRule(UnsupportedFilter) err = %v, want Unimplemented", err)
	}
}

func TestPropagateTopicDupWindowRollback(t *testing.T) {
	ctx := context.Background()
	windows := map[string]int{"sub-a": 600, "sub-b": 600}
	prevs := []subWindowPrev{
		{url: "sub-a", windowSecs: 600},
		{url: "sub-b", windowSecs: 600},
	}

	err := applyDupWindows(ctx, prevs, 1200, func(_ context.Context, url string, attrs map[string]int) error {
		if url == "sub-b" && attrs[attrDupDetectionWindow] == 1200 {
			return cerrors.Newf(cerrors.NotFound, "queue %q not found", url)
		}

		windows[url] = attrs[attrDupDetectionWindow]

		return nil
	})
	if !cerrors.IsNotFound(err) {
		t.Fatalf("applyDupWindows err = %v, want NotFound", err)
	}

	if windows["sub-a"] != 600 || windows["sub-b"] != 600 {
		t.Fatalf("windows after rollback = %v, want sub-a=600 sub-b=600", windows)
	}
}

func TestAtomCustomDefaultRuleAndNameValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	ref := driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "nsatomrules"}

	if _, _, err := m.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatalf("PutNamespace: %v", err)
	}

	if _, err := m.CreateTopic(ctx, ref, "t1", &driver.AzureTopicSettings{}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err := m.CreateSubscription(ctx, ref, "t1", "orders-sub", &driver.AzureSubscriptionSettings{
		DefaultRuleName: "orders",
		DefaultRule: &driver.AzureRuleSettings{
			FilterType: filterTypeSQL,
			SQLFilter:  &driver.AzureSQLExpression{Expression: "1=0"},
		},
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	subRef := &driver.AzureSubscriptionRef{Namespace: ref, Topic: "t1", Name: "orders-sub"}

	got, err := m.GetRule(ctx, subRef, "orders")
	if err != nil || got.Settings.SQLFilter == nil || got.Settings.SQLFilter.Expression != "1=0" {
		t.Fatalf("GetRule(orders) = (%+v, %v)", got, err)
	}

	if _, err := m.GetRule(ctx, subRef, defaultRuleName); !cerrors.IsNotFound(err) {
		t.Fatalf("GetRule($Default) err = %v, want NotFound", err)
	}

	if _, err := m.CreateSubscription(ctx, ref, "t1", "a/b", &driver.AzureSubscriptionSettings{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateSubscription(a/b) err = %v, want InvalidArgument", err)
	}

	if _, err := m.PutSubscription(ctx, ref, "t1", "a/b", &driver.AzureSubscriptionSettings{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PutSubscription(a/b) err = %v, want InvalidArgument", err)
	}

	if _, err := m.CreateSubscription(ctx, ref, "t1", "bad-def", &driver.AzureSubscriptionSettings{
		DefaultRuleName: "a/b",
	}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateSubscription(DefaultRuleName=a/b) err = %v, want InvalidArgument", err)
	}

	if _, err := m.CreateRule(ctx, subRef, "a/b", &driver.AzureRuleSettings{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateRule(a/b) err = %v, want InvalidArgument", err)
	}

	if _, err := m.PutRule(ctx, subRef, "a/b", &driver.AzureRuleSettings{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("PutRule(a/b) err = %v, want InvalidArgument", err)
	}

	if _, err := m.UpdateRule(ctx, subRef, "a/b", &driver.AzureRuleSettings{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("UpdateRule(a/b) err = %v, want InvalidArgument", err)
	}
}

func TestAtomQueueAndTopicAuthorizationRules(t *testing.T) {
	ctx := context.Background()
	m, clk := newTestMock()
	ref := driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "nsatomauth"}

	if _, _, err := m.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatalf("PutNamespace: %v", err)
	}

	t0 := clk.Now().UTC()
	q, err := m.CreateNamespaceQueue(ctx, ref, "qauth", &driver.AzureQueueSettings{
		AuthorizationRules: []driver.AzureAuthorizationRule{
			{Name: "app", Rights: []string{"listen", "send"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateNamespaceQueue: %v", err)
	}

	if len(q.AuthorizationRules) != 1 || q.AuthorizationRules[0].PrimaryKey == "" || q.AuthorizationRules[0].SecondaryKey == "" {
		t.Fatalf("queue AuthorizationRules = %+v", q.AuthorizationRules)
	}

	origKey := q.AuthorizationRules[0].PrimaryKey
	if !q.AuthorizationRules[0].CreatedAt.Equal(t0) || !q.AuthorizationRules[0].UpdatedAt.Equal(t0) {
		t.Fatalf("timestamps = (%v, %v), want %v", q.AuthorizationRules[0].CreatedAt, q.AuthorizationRules[0].UpdatedAt, t0)
	}

	clk.Advance(time.Minute)
	t1 := clk.Now().UTC()

	// Updating rights with omitted keys keeps keys and CreatedAt, updates UpdatedAt.
	q, err = m.UpdateNamespaceQueue(ctx, ref, "qauth", &driver.AzureQueueSettings{
		AuthorizationRules: []driver.AzureAuthorizationRule{
			{Name: "app", Rights: []string{"Send"}},
		},
	})
	if err != nil || len(q.AuthorizationRules) != 1 || q.AuthorizationRules[0].PrimaryKey != origKey ||
		!q.AuthorizationRules[0].CreatedAt.Equal(t0) || !q.AuthorizationRules[0].UpdatedAt.Equal(t1) {
		t.Fatalf("UpdateNamespaceQueue = (%+v, %v)", q, err)
	}

	// ARM PutNamespaceQueue with nil AuthorizationRules preserves existing rules.
	q, err = m.PutNamespaceQueue(ctx, ref, "qauth", &driver.AzureQueueSettings{MaxDeliveryCount: 9})
	if err != nil || len(q.AuthorizationRules) != 1 || q.AuthorizationRules[0].PrimaryKey != origKey {
		t.Fatalf("PutNamespaceQueue(nil auth) = (%+v, %v)", q, err)
	}

	// Invalid rights, duplicate names, and >12 rules fail atomically.
	tooMany := make([]driver.AzureAuthorizationRule, maxAuthRulesPerScope+1)
	for i := range tooMany {
		tooMany[i] = driver.AzureAuthorizationRule{Name: fmt.Sprintf("r%d", i), Rights: []string{"Listen"}}
	}

	for _, bad := range [][]driver.AzureAuthorizationRule{
		{{Name: "app", Rights: []string{"Manage"}}},
		{{Name: "dup", Rights: []string{"Listen"}}, {Name: "DUP", Rights: []string{"Send"}}},
		tooMany,
	} {
		if _, err := m.UpdateNamespaceQueue(ctx, ref, "qauth", &driver.AzureQueueSettings{AuthorizationRules: bad}); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("UpdateNamespaceQueue(%+v) err = %v, want InvalidArgument", bad, err)
		}
	}

	gotQ, err := m.GetNamespaceQueue(ctx, ref, "qauth")
	if err != nil || len(gotQ.AuthorizationRules) != 1 || gotQ.AuthorizationRules[0].Name != "app" {
		t.Fatalf("GetNamespaceQueue after failed updates = (%+v, %v)", gotQ, err)
	}

	// Empty non-nil slice clears rules.
	q, err = m.UpdateNamespaceQueue(ctx, ref, "qauth", &driver.AzureQueueSettings{AuthorizationRules: []driver.AzureAuthorizationRule{}})
	if err != nil || len(q.AuthorizationRules) != 0 {
		t.Fatalf("UpdateNamespaceQueue(clear) = (%+v, %v)", q, err)
	}

	// Same round trip for topics.
	top, err := m.CreateTopic(ctx, ref, "tauth", &driver.AzureTopicSettings{
		AuthorizationRules: []driver.AzureAuthorizationRule{
			{Name: "pub", Rights: []string{"Send"}, PrimaryKey: "pk1", SecondaryKey: "sk1"},
		},
	})
	if err != nil || len(top.AuthorizationRules) != 1 || top.AuthorizationRules[0].PrimaryKey != "pk1" {
		t.Fatalf("CreateTopic = (%+v, %v)", top, err)
	}

	top, err = m.PutTopic(ctx, ref, "tauth", &driver.AzureTopicSettings{})
	if err != nil || len(top.AuthorizationRules) != 1 || top.AuthorizationRules[0].PrimaryKey != "pk1" {
		t.Fatalf("PutTopic(nil auth) = (%+v, %v)", top, err)
	}

	top, err = m.UpdateTopic(ctx, ref, "tauth", &driver.AzureTopicSettings{AuthorizationRules: []driver.AzureAuthorizationRule{}})
	if err != nil || len(top.AuthorizationRules) != 0 {
		t.Fatalf("UpdateTopic(clear) = (%+v, %v)", top, err)
	}
}

func TestLegacySnapshotSameNameQueueAndTopicUpdate(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	ref := driver.AzureNamespaceRef{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "nslegacy"}

	if _, _, err := src.PutNamespace(ctx, ref, &driver.AzureNamespaceInput{Location: "eastus"}); err != nil {
		t.Fatalf("PutNamespace: %v", err)
	}

	if _, err := src.CreateNamespaceQueue(ctx, ref, "shared", &driver.AzureQueueSettings{MaxDeliveryCount: 5}); err != nil {
		t.Fatalf("CreateNamespaceQueue: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Take snapshot: %v", err)
	}

	var snap serviceBusSnapshot
	if err := json.Unmarshal(data.State, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	ns := snap.Namespaces[namespaceKey(ref.Name)]
	ns.Topics["shared"] = &topicRecord{
		Settings:  driver.AzureTopicSettings{MaxSizeInMegabytes: defaultMaxSizeMB},
		Subs:      map[string]*subscriptionRecord{},
		AuthRules: map[string]*authRuleRecord{},
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	dst, _ := newTestMock()
	if err := dst.Restore(ctx, snapshot.Segment{State: raw}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if _, err := dst.PutNamespaceQueue(ctx, ref, "shared", &driver.AzureQueueSettings{MaxDeliveryCount: 8}); err != nil {
		t.Fatalf("PutNamespaceQueue(shared) on legacy snapshot: %v", err)
	}

	if _, err := dst.PutTopic(ctx, ref, "shared", &driver.AzureTopicSettings{UserMetadata: "ok"}); err != nil {
		t.Fatalf("PutTopic(shared) on legacy snapshot: %v", err)
	}
}
