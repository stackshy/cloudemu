package eventarc

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ driver.EventarcTriggers = (*Mock)(nil)

const (
	verbCreate = "create"
	verbUpdate = "update"
	verbDelete = "delete"
)

// The describe functions of the methods marked //cloudemu:operation. Target is
// the trigger or resource and Result its driver value, also for a delete.

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) putEventarcTriggerOperation(_ context.Context, w driver.EventarcTriggerWrite, out *driver.Rule) (opdriver.Start, bool) {
	return m.operation(w.Verb, w.Ref, out)
}

func (m *Mock) createEventarcTriggerOperation(
	_ context.Context, cfg *driver.EventarcTriggerConfig, out *driver.Rule,
) (opdriver.Start, bool) {
	return m.operation(verbCreate, cfg.Ref, out)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) deleteEventarcTriggerOperation(
	_ context.Context, del driver.EventarcTriggerDelete, out *driver.Rule,
) (opdriver.Start, bool) {
	return m.operation(verbDelete, del.Ref, out)
}

func (m *Mock) createEventarcResourceOperation(
	_ context.Context, ref driver.EventarcRef, _ map[string]any, _ bool, out *driver.EventarcResource,
) (opdriver.Start, bool) {
	return m.operation(verbCreate, ref, out)
}

// updateEventarcResourceOperation is false for the Google channel config,
// whose update answers the config itself.
func (m *Mock) updateEventarcResourceOperation(
	_ context.Context, ref driver.EventarcRef, _ map[string]any, _ []string, _ bool, out *driver.EventarcResource,
) (opdriver.Start, bool) {
	if ref.Kind == driver.EventarcGoogleChannelConfig {
		return opdriver.Start{}, false
	}

	return m.operation(verbUpdate, ref, out)
}

func (m *Mock) deleteEventarcResourceOperation(
	_ context.Context, ref driver.EventarcRef, _ string, _ bool, out *driver.EventarcResource,
) (opdriver.Start, bool) {
	return m.operation(verbDelete, ref, out)
}

// operation describes the operation that did verb on ref.
func (m *Mock) operation(verb string, ref driver.EventarcRef, result any) (opdriver.Start, bool) {
	raw, err := json.Marshal(result)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := "projects/" + ref.Project + "/locations/" + ref.Location

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.EventarcOperationService,
		Parent:  parent,
		Type:    verb,
		Target:  ref.Name(),
		Result:  raw,
	}, true
}

// PutEventarcTrigger stores a trigger's rule and target. A create that fails
// leaves nothing behind.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the write is a value like every other driver input.
func (m *Mock) PutEventarcTrigger(ctx context.Context, w driver.EventarcTriggerWrite) (*driver.Rule, error) {
	old, err := m.GetRule(ctx, w.Rule.EventBus, w.Rule.Name)
	exists := err == nil

	var stored []driver.Target
	if exists {
		stored = old.Targets
	}

	if err := m.checkRunDestination(ctx, cmp.Or(w.Ref.Project, m.opts.ProjectID), w.Rule.Targets, stored); err != nil {
		return nil, err
	}

	if w.ValidateOnly {
		return &w.Rule, nil
	}

	if _, err := m.PutRule(ctx, &driver.RuleConfig{
		Name: w.Rule.Name, EventBus: w.Rule.EventBus, EventPattern: w.Rule.EventPattern,
		Description: w.Rule.Description, State: w.Rule.State,
	}); err != nil {
		return nil, err
	}

	if err := m.PutTargets(ctx, w.Rule.EventBus, w.Rule.Name, w.Rule.Targets); err != nil {
		if !exists {
			_ = m.DeleteRule(ctx, w.Rule.EventBus, w.Rule.Name)
		}

		return nil, err
	}

	return m.GetRule(ctx, w.Rule.EventBus, w.Rule.Name)
}

// DeleteEventarcTrigger removes a trigger's rule.
//
//cloudemu:operation lro
//nolint:gocritic // hugeParam: the request is a value like every other driver input.
func (m *Mock) DeleteEventarcTrigger(ctx context.Context, del driver.EventarcTriggerDelete) (*driver.Rule, error) {
	rule, err := m.GetRule(ctx, del.EventBus, del.Ref.ID)
	if err != nil || del.ValidateOnly {
		return rule, err
	}

	if err := m.DeleteRule(ctx, del.EventBus, del.Ref.ID); err != nil {
		return nil, err
	}

	return rule, nil
}
