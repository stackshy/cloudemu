package eventgrid

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	resourceEventPrefix      = "Microsoft.Resources.Resource"
	resourceEventDataVersion = "2"
	// resourceEventWorkers is how many Resource Manager operations have their
	// events published at once. The webhook calls run on the delivery pool.
	resourceEventWorkers = 4
)

// PublishResourceEvents raises the event of a completed Resource Manager
// operation at the scope of its subscription and of its resource group, where
// event subscriptions and Microsoft.Resources system topics pick it up. The
// publish runs on the provider's pool, so the operation never waits for a
// subscriber, and a reset or shutdown stops what is pending. When the queue is
// full the events are dropped and counted as DroppedEventCount.
func (m *Mock) PublishResourceEvents(ctx context.Context, op *driver.ResourceOperation) error {
	scopes := m.listeningScopes(op)
	if len(scopes) == 0 {
		return nil
	}

	data, err := json.Marshal(resourceEventData(op))
	if err != nil {
		return fmt.Errorf("eventgrid: encode resource event: %w", err)
	}

	now := m.opts.Clock.Now()
	events := make([]driver.Event, 0, len(scopes))

	for _, sc := range scopes {
		events = append(events, driver.Event{
			ID:          idgen.UUID(),
			Source:      sc,
			DetailType:  resourceEventType(op.Name),
			Detail:      string(data),
			Time:        now,
			EventBus:    deliveryBusName(sc),
			Subject:     op.ResourceURI,
			DataVersion: resourceEventDataVersion,
			Topic:       sc,
		})
	}

	depth := recursionguard.Depth(ctx)

	queued := m.resourceEvents.Submit(func(poolCtx context.Context) {
		m.publish(recursionguard.WithDepth(poolCtx, depth), events)
	})
	if !queued {
		for i := range events {
			m.countDropped(ctx, events[i].EventBus)
		}
	}

	return nil
}

// listeningScopes returns the scopes of op that have an event subscription or a
// system topic with one.
func (m *Mock) listeningScopes(op *driver.ResourceOperation) []string {
	scopes := []string{"/subscriptions/" + op.Subscription}
	if op.ResourceGroup != "" {
		scopes = append(scopes, scopes[0]+"/resourceGroups/"+op.ResourceGroup)
	}

	var out []string

	for _, sc := range scopes {
		if m.hasListener(sc) {
			out = append(out, sc)
		}
	}

	return out
}

func (m *Mock) hasListener(sc string) bool {
	same := func(id string) bool { return strings.EqualFold(strings.TrimRight(id, "/"), sc) }

	return m.scopedSubs.Any(func(_ string, sub driver.EventGridScopedSubscription) bool { return same(sub.Scope) }) ||
		m.systemTopics.Any(func(_ string, d *systemTopicData) bool { return len(d.Subscriptions) > 0 && same(d.Topic.Source) })
}

// resourceEventType returns the success event type of an operation name.
func resourceEventType(operation string) string {
	switch operation[strings.LastIndexByte(operation, '/')+1:] {
	case "write":
		return resourceEventPrefix + "WriteSuccess"
	case "delete":
		return resourceEventPrefix + "DeleteSuccess"
	default:
		return resourceEventPrefix + "ActionSuccess"
	}
}

// resourceEventData is the data object of a Resource Manager event.
func resourceEventData(op *driver.ResourceOperation) map[string]any {
	correlation := op.CorrelationID
	if correlation == "" {
		correlation = idgen.UUID()
	}

	return map[string]any{
		"authorization": map[string]any{"scope": op.ResourceURI, "action": op.Name},
		"claims":        map[string]any{},
		"correlationId": correlation,
		"httpRequest": map[string]any{
			"clientRequestId": op.HTTP.ClientRequestID,
			"clientIpAddress": op.HTTP.ClientIPAddress,
			"method":          op.HTTP.Method,
			"url":             op.HTTP.URL,
		},
		"resourceProvider": op.Provider,
		"resourceUri":      op.ResourceURI,
		"operationName":    op.Name,
		"status":           "Succeeded",
		"subscriptionId":   op.Subscription,
		"tenantId":         "",
	}
}
