package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Event Bus Tests
func TestEventBusOperations(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    ebdriver.EventBus
	}{
		{"AWS", awsP.EventBridge},
		{"Azure", azureP.EventGrid},
		{"GCP", gcpP.Eventarc},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// CreateEventBus
			bus, err := p.d.CreateEventBus(ctx, ebdriver.EventBusConfig{
				Name: "test-bus",
				Tags: map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreateEventBus: %v", err)
			}
			if bus.Name != "test-bus" {
				t.Errorf("expected bus name test-bus, got %s", bus.Name)
			}

			// GetEventBus
			gotBus, err := p.d.GetEventBus(ctx, "test-bus")
			if err != nil {
				t.Fatalf("GetEventBus: %v", err)
			}
			if gotBus.Name != "test-bus" {
				t.Errorf("expected test-bus, got %s", gotBus.Name)
			}

			// ListEventBuses
			buses, err := p.d.ListEventBuses(ctx, scope.Scope{})
			if err != nil {
				t.Fatalf("ListEventBuses: %v", err)
			}
			if len(buses) < 1 {
				t.Errorf("expected at least 1 bus, got %d", len(buses))
			}

			// PutRule
			rule, err := p.d.PutRule(ctx, &ebdriver.RuleConfig{
				Name:         "test-rule",
				EventBus:     "test-bus",
				Description:  "test rule",
				EventPattern: `{"source":["my.app"]}`,
				State:        "ENABLED",
			})
			if err != nil {
				t.Fatalf("PutRule: %v", err)
			}
			if rule.Name != "test-rule" {
				t.Errorf("expected rule name test-rule, got %s", rule.Name)
			}

			// GetRule
			gotRule, err := p.d.GetRule(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("GetRule: %v", err)
			}
			if gotRule.State != "ENABLED" {
				t.Errorf("expected ENABLED, got %s", gotRule.State)
			}

			// ListRules
			rules, err := p.d.ListRules(ctx, "test-bus")
			if err != nil {
				t.Fatalf("ListRules: %v", err)
			}
			if len(rules) != 1 {
				t.Errorf("expected 1 rule, got %d", len(rules))
			}

			// DisableRule
			err = p.d.DisableRule(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("DisableRule: %v", err)
			}
			gotRule, err = p.d.GetRule(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("GetRule after disable: %v", err)
			}
			if gotRule.State != "DISABLED" {
				t.Errorf("expected DISABLED, got %s", gotRule.State)
			}

			// EnableRule
			err = p.d.EnableRule(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("EnableRule: %v", err)
			}

			// PutTargets
			err = p.d.PutTargets(ctx, "test-bus", "test-rule", []ebdriver.Target{
				{ID: "target-1", ARN: "arn:aws:lambda:us-east-1:123456:function:my-func"},
			})
			if err != nil {
				t.Fatalf("PutTargets: %v", err)
			}

			// ListTargets
			targets, err := p.d.ListTargets(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("ListTargets: %v", err)
			}
			if len(targets) != 1 {
				t.Errorf("expected 1 target, got %d", len(targets))
			}

			// RemoveTargets
			err = p.d.RemoveTargets(ctx, "test-bus", "test-rule", []string{"target-1"})
			if err != nil {
				t.Fatalf("RemoveTargets: %v", err)
			}
			targets, err = p.d.ListTargets(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("ListTargets after remove: %v", err)
			}
			if len(targets) != 0 {
				t.Errorf("expected 0 targets after remove, got %d", len(targets))
			}

			// DeleteRule
			err = p.d.DeleteRule(ctx, "test-bus", "test-rule")
			if err != nil {
				t.Fatalf("DeleteRule: %v", err)
			}

			// DeleteEventBus
			err = p.d.DeleteEventBus(ctx, "test-bus")
			if err != nil {
				t.Fatalf("DeleteEventBus: %v", err)
			}
			_, err = p.d.GetEventBus(ctx, "test-bus")
			if err == nil {
				t.Errorf("expected error after deleting bus, got nil")
			}
		})
	}
}

func TestEventPatternMatching(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    ebdriver.EventBus
	}{
		{"AWS", awsP.EventBridge},
		{"Azure", azureP.EventGrid},
		{"GCP", gcpP.Eventarc},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: "pattern-bus"})
			if err != nil {
				t.Fatalf("CreateEventBus: %v", err)
			}

			_, err = p.d.PutRule(ctx, &ebdriver.RuleConfig{
				Name:         "pattern-rule",
				EventBus:     "pattern-bus",
				EventPattern: `{"source":["my.app"]}`,
				State:        "ENABLED",
			})
			if err != nil {
				t.Fatalf("PutRule: %v", err)
			}

			result, err := p.d.PutEvents(ctx, []ebdriver.Event{
				{
					Source:     "my.app",
					DetailType: "OrderCreated",
					Detail:     `{"orderId":"123"}`,
					EventBus:   "pattern-bus",
				},
			})
			if err != nil {
				t.Fatalf("PutEvents: %v", err)
			}
			if result.SuccessCount != 1 {
				t.Errorf("expected 1 success, got %d", result.SuccessCount)
			}

			history, err := p.d.GetEventHistory(ctx, "pattern-bus", 10)
			if err != nil {
				t.Fatalf("GetEventHistory: %v", err)
			}
			if len(history) < 1 {
				t.Errorf("expected at least 1 event in history, got %d", len(history))
			}
		})
	}
}
